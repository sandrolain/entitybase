package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/telemetry"
)

const (
	maxJWKSBytes       = 1 << 20
	minRefreshInterval = 10 * time.Second
)

type refreshFlight struct {
	done       chan struct{}
	err        error
	unknownKid bool
}

type keyCache struct {
	cfg    config.AuthConfig
	client *http.Client
	now    func() time.Time

	mu            sync.Mutex
	keys          jwk.Set
	loadedAt      time.Time
	attemptedAt   time.Time
	refreshFailed bool
	flight        *refreshFlight
}

func (c *keyCache) key(ctx context.Context, kid string) (jwk.Key, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		var key jwk.Key
		var found bool
		if c.keys != nil {
			key, found = c.keys.LookupKeyID(kid)
		}
		if c.cfg.JWKSFile != "" {
			c.mu.Unlock()
			if found {
				return key, nil
			}
			return nil, errors.New("unknown JWT key ID")
		}
		now := c.now()
		age := now.Sub(c.loadedAt)
		if found && age < c.cfg.RefreshInterval && age <= c.cfg.MaxStale {
			c.mu.Unlock()
			return key, nil
		}
		if flight := c.flight; flight != nil {
			c.mu.Unlock()
			select {
			case <-flight.done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		// Unknown keys and failed refreshes share the minimum retry interval.
		if (!found || c.refreshFailed) && !c.attemptedAt.IsZero() && now.Sub(c.attemptedAt) < minRefreshInterval {
			c.mu.Unlock()
			if found && age <= c.cfg.MaxStale {
				return key, nil
			}
			if found {
				return nil, errors.New("JWKS cache expired")
			}
			return nil, errors.New("unknown JWT key ID")
		}
		flight := c.startRefreshLocked(!found)
		c.mu.Unlock()
		go c.refresh(context.WithoutCancel(ctx), flight)
		select {
		case <-flight.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (c *keyCache) reload(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if flight := c.flight; flight != nil {
		c.mu.Unlock()
		select {
		case <-flight.done:
			return flight.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	flight := c.startRefreshLocked(false)
	c.mu.Unlock()
	go c.refresh(context.WithoutCancel(ctx), flight)
	select {
	case <-flight.done:
		return flight.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startRefreshLocked registers the single in-flight fetch while holding mu.
func (c *keyCache) startRefreshLocked(unknownKid bool) *refreshFlight {
	flight := &refreshFlight{done: make(chan struct{}), unknownKid: unknownKid}
	c.flight = flight
	c.attemptedAt = c.now()
	return flight
}

func (c *keyCache) refresh(ctx context.Context, flight *refreshFlight) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	keys, err := c.fetch(ctx)
	if flight.unknownKid {
		result := "ok"
		if err != nil {
			result = "error"
		}
		telemetry.RecordUnknownKIDRefresh(ctx, result)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refreshFailed = err != nil
	if err == nil {
		c.keys = keys
		c.loadedAt = c.now()
	}
	// Rate-limit from completion as well, including slow failed requests.
	c.attemptedAt = c.now()
	flight.err = err
	c.flight = nil
	close(flight.done)
}

func (c *keyCache) fetch(ctx context.Context) (jwk.Set, error) {
	var reader io.ReadCloser
	if c.cfg.JWKSFile != "" {
		file, err := os.Open(c.cfg.JWKSFile)
		if err != nil {
			return nil, errors.New("cannot open JWKS file")
		}
		reader = file
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.cfg.JWKSURL, nil)
		if err != nil {
			return nil, errors.New("cannot create JWKS request")
		}
		response, err := c.client.Do(req)
		if err != nil {
			return nil, errors.New("JWKS request failed")
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close()
			return nil, errors.New("JWKS response rejected")
		}
		reader = response.Body
	}
	defer func() { _ = reader.Close() }()
	data, err := io.ReadAll(io.LimitReader(reader, maxJWKSBytes+1))
	if err != nil || len(data) > maxJWKSBytes {
		return nil, errors.New("JWKS read failed or size limit exceeded")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	keys, err := jwk.Parse(data)
	if err != nil || keys.Len() == 0 {
		return nil, errors.New("invalid or empty JWKS")
	}
	for i := 0; i < keys.Len(); i++ {
		key, _ := keys.Key(i)
		if key.Validate() != nil {
			return nil, errors.New("invalid JWKS key")
		}
	}
	return keys, nil
}
