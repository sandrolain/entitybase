package auth

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/sandrolain/entitybase/internal/httpx"
)

type identityKey struct{}
type disabledKey struct{}
type tenantKey struct{}
type attemptKey struct{}
type attempt struct {
	id      Identity
	err     error
	checked bool
}

// TenantRequired reports whether authentication requires a tenant claim.
func TenantRequired(ctx context.Context) bool {
	required, _ := ctx.Value(tenantKey{}).(bool)
	return required
}

// FromContext returns the verified identity, if present.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(Identity)
	return id, ok
}

// Disabled reports whether authentication is explicitly disabled for this request.
func Disabled(ctx context.Context) bool {
	disabled, _ := ctx.Value(disabledKey{}).(bool)
	return disabled
}

// Propagate returns ctx carrying the authentication result held by from.
func Propagate(ctx, from context.Context) context.Context {
	for _, key := range []any{identityKey{}, disabledKey{}, tenantKey{}} {
		if value := from.Value(key); value != nil {
			ctx = context.WithValue(ctx, key, value)
		}
	}
	return ctx
}

// Authenticate verifies a token and returns ctx carrying the identity, for
// transports without HTTP headers.
func (v *Verifier) Authenticate(ctx context.Context, token string) (context.Context, error) {
	if v.cfg.Disabled {
		return context.WithValue(ctx, disabledKey{}, true), nil
	}
	id, err := v.Verify(ctx, token)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, tenantKey{}, v.cfg.Claims.Tenant != "")
	return context.WithValue(ctx, identityKey{}, id), nil
}

// Middleware authenticates requests and optionally requires the configured admin role.
// Health and readiness probes are public on both listeners.
func (v *Verifier) Middleware(next http.Handler, requireAdmin bool) http.Handler {
	return v.middleware(next, requireAdmin, nil)
}
func (v *Verifier) MiddlewareAudit(next http.Handler, requireAdmin bool, denied func(*http.Request, string, int)) http.Handler {
	return v.middleware(next, requireAdmin, denied)
}
func (v *Verifier) middleware(next http.Handler, requireAdmin bool, denied func(*http.Request, string, int)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v.cfg.Disabled {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), disabledKey{}, true)))
			return
		}
		probe := (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			(r.URL.Path == "/healthz" || r.URL.Path == "/readyz")
		adminOnly := requireAdmin && !probe
		r = r.WithContext(context.WithValue(r.Context(), tenantKey{}, v.cfg.Claims.Tenant != ""))
		values := r.Header.Values("Authorization")
		if len(values) == 0 {
			if adminOnly || (!probe && TenantRequired(r.Context())) {
				if denied != nil {
					denied(r, "anonymous", http.StatusUnauthorized)
				}
				unauthorized(w)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		if len(values) != 1 {
			if denied != nil {
				denied(r, "anonymous", http.StatusUnauthorized)
			}
			unauthorized(w)
			return
		}
		scheme, token, ok := strings.Cut(values[0], " ")
		token = strings.TrimLeft(token, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t\r\n,") {
			if denied != nil {
				denied(r, "anonymous", http.StatusUnauthorized)
			}
			unauthorized(w)
			return
		}
		id, err := Identity{}, error(nil)
		if pre, ok := r.Context().Value(attemptKey{}).(attempt); ok && pre.checked {
			id, err = pre.id, pre.err
		} else {
			id, err = v.Verify(r.Context(), token)
		}
		if err != nil {
			if denied != nil {
				denied(r, "anonymous", http.StatusUnauthorized)
			}
			unauthorized(w)
			return
		}
		if adminOnly && !slices.Contains(id.Roles, v.cfg.AdminRole) {
			if denied != nil {
				denied(r, id.Subject, http.StatusForbidden)
			}
			httpx.WriteProblem(w, http.StatusForbidden, "Forbidden")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpx.WriteProblem(w, http.StatusUnauthorized, "Unauthorized")
}
