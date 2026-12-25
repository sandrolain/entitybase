package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/registry"
	"github.com/sandrolain/entitybase/internal/store"
	"github.com/sandrolain/entitybase/internal/telemetry"
)

const (
	batchSize = 50
	parallel  = 4
)

type Worker struct {
	store           store.Store
	catalog         *catalog.Catalog
	client          *http.Client
	logger          *slog.Logger
	lastWarning     time.Time
	pendingInterval time.Duration
}

func New(s store.Store, c *catalog.Catalog, logger *slog.Logger) *Worker {
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		store: s, catalog: c, logger: logger,
		pendingInterval: time.Minute,
		client:          &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// Run polls the outbox once per second and joins all active deliveries on exit.
func (w *Worker) Run(ctx context.Context) {
	observeDone := make(chan struct{})
	go func() {
		defer close(observeDone)
		w.observePending(ctx)
		ticker := time.NewTicker(w.pendingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				w.observePending(ctx)
			}
		}
	}()
	defer func() { <-observeDone }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := w.poll(ctx); err != nil && ctx.Err() == nil {
			w.logger.ErrorContext(ctx, "webhook outbox poll failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) observePending(ctx context.Context) {
	now := time.Now()
	count, err := w.store.PendingDeliveries(ctx)
	if err != nil {
		w.logger.ErrorContext(ctx, "count pending webhook deliveries", "error", err)
		return
	}
	telemetry.RecordWebhookPending(ctx, count)
	if count > 1000 && (w.lastWarning.IsZero() || now.Sub(w.lastWarning) >= time.Hour) {
		w.logger.WarnContext(ctx, "webhook delivery queue is large", "pending", count)
		w.lastWarning = now
	}
}

func (w *Worker) poll(ctx context.Context) error {
	deliveries, err := w.store.DueDeliveries(ctx, time.Now().UTC(), batchSize)
	if err != nil || len(deliveries) == 0 {
		return err
	}
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for _, d := range deliveries {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(d store.Delivery) {
			defer wg.Done()
			defer func() { <-sem }()
			w.deliver(ctx, d)
		}(d)
	}
	wg.Wait()
	return nil
}

type payload struct {
	ID       string          `json:"id"`
	Event    string          `json:"event"`
	Entity   string          `json:"entity"`
	RecordID string          `json:"record_id"`
	Tenant   string          `json:"tenant,omitempty"`
	Revision int             `json:"revision"`
	Occurred time.Time       `json:"occurred_at"`
	Record   json.RawMessage `json:"record"`
}

func (w *Worker) deliver(ctx context.Context, d store.Delivery) {
	if ctx.Err() != nil {
		return
	}
	version, err := w.store.GetEntity(ctx, d.Entity)
	if err != nil {
		w.fail(ctx, d, "entity definition is missing", true)
		return
	}
	entity, err := registry.Parse(version.Definition)
	if err != nil {
		w.fail(ctx, d, "entity definition is invalid", true)
		return
	}
	var hook *registry.Webhook
	for i := range entity.Webhooks {
		if entity.Webhooks[i].Name == d.Webhook {
			hook = &entity.Webhooks[i]
			break
		}
	}
	if hook == nil {
		w.fail(ctx, d, "webhook definition is missing", true)
		return
	}
	secret, ok := os.LookupEnv(hook.SecretEnv)
	if !ok || secret == "" {
		w.fail(ctx, d, "webhook secret is missing or empty", false)
		return
	}
	body, err := json.Marshal(payload{ID: d.ID, Event: d.Event, Entity: d.Entity, RecordID: d.RecordID, Tenant: d.TenantID, Revision: d.Revision, Occurred: d.OccurredAt, Record: d.Data})
	if err != nil {
		w.fail(ctx, d, "invalid delivery payload", true)
		return
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts + "."))
	_, _ = mac.Write(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook.URL, bytes.NewReader(body))
	if err != nil {
		w.fail(ctx, d, "invalid webhook request", true)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Entitybase-Event-Id", d.ID)
	req.Header.Set("X-Entitybase-Timestamp", ts)
	req.Header.Set("X-Entitybase-Signature", "v1="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := w.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		w.fail(ctx, d, "webhook request failed", false)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4*1024))
	_ = resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if err := w.store.CompleteDelivery(ctx, d.ID); err != nil && ctx.Err() == nil {
			w.logger.ErrorContext(ctx, "complete webhook delivery", "id", d.ID, "error", err)
			telemetry.RecordWebhookDelivery(ctx, d.Entity, "retry")
		} else if err == nil {
			telemetry.RecordWebhookDelivery(ctx, d.Entity, "success")
		}
		return
	}
	w.fail(ctx, d, fmt.Sprintf("webhook returned HTTP %d", resp.StatusCode), false)
}

func (w *Worker) fail(ctx context.Context, d store.Delivery, message string, final bool) {
	if ctx.Err() != nil {
		return
	}
	attempt := d.Attempts + 1
	if attempt >= 10 {
		final = true
	}
	result := "retry"
	if final {
		result = "failed"
	}
	telemetry.RecordWebhookDelivery(ctx, d.Entity, result)
	backoff := 10 * time.Second
	for i := 1; i < attempt && backoff < time.Hour; i++ {
		backoff *= 2
	}
	if backoff > time.Hour {
		backoff = time.Hour
	}
	if err := w.store.FailDelivery(ctx, d.ID, message, time.Now().UTC().Add(backoff), final); err != nil && ctx.Err() == nil {
		w.logger.ErrorContext(ctx, "record webhook delivery failure", "id", d.ID, "error", err)
	}
}
