package admin

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/store"
)

type deliveryService struct {
	store store.Store
	sink  audit.Sink
}

type deliveryView struct {
	ID          string    `json:"id"`
	Entity      string    `json:"entity"`
	Webhook     string    `json:"webhook"`
	Event       string    `json:"event"`
	RecordID    string    `json:"record_id"`
	Revision    int       `json:"revision"`
	OccurredAt  time.Time `json:"occurred_at"`
	Attempts    int       `json:"attempts"`
	NextAttempt time.Time `json:"next_attempt"`
	Status      string    `json:"status"`
	LastError   string    `json:"last_error"`
}

func adminTenant(r *http.Request) *string {
	if !auth.TenantRequired(r.Context()) {
		return nil
	}
	id, _ := auth.FromContext(r.Context())
	return &id.Tenant
}

func (s deliveryService) list(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	if !r.URL.Query().Has("status") {
		status = "failed"
	}
	if status != "failed" && status != "pending" {
		httpx.WriteProblem(w, http.StatusBadRequest, "Invalid status")
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			httpx.WriteProblem(w, http.StatusBadRequest, "Invalid limit")
			return
		}
		limit = min(value, 200)
	}
	items, err := s.store.ListDeliveriesForTenant(r.Context(), status, limit, adminTenant(r))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	result := make([]deliveryView, 0, len(items))
	for _, d := range items {
		result = append(result, deliveryView{ID: d.ID, Entity: d.Entity, Webhook: d.Webhook, Event: d.Event,
			RecordID: d.RecordID, Revision: d.Revision, OccurredAt: d.OccurredAt, Attempts: d.Attempts,
			NextAttempt: d.NextAttempt, Status: d.Status, LastError: d.LastError})
	}
	httpx.JSON(w, http.StatusOK, result)
}

func (s deliveryService) retry(w http.ResponseWriter, r *http.Request) {
	err := s.store.RetryDeliveryForTenant(r.Context(), r.PathValue("id"), adminTenant(r))
	status := http.StatusNoContent
	if err != nil {
		status = http.StatusInternalServerError
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
	}
	if s.sink != nil {
		action := "webhook_delivery_retry_success"
		if err != nil {
			action = "webhook_delivery_retry_failure"
		}
		s.sink.Record(audit.Entry(action, actor(r), r.Method, r.URL.Path, status))
	}
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(status)
}
