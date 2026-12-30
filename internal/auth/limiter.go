package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sandrolain/entitybase/internal/httpx"
	"golang.org/x/time/rate"
)

// Limiter bounds the number of per-subject/IP buckets and evicts idle buckets.
type Limiter struct {
	mu         sync.Mutex
	buckets    map[string]*bucket
	subjects   map[[sha256.Size]byte]string
	rps        rate.Limit
	burst, max int
	now        func() time.Time
}
type bucket struct {
	l    *rate.Limiter
	last time.Time
}

func NewLimiter(rps float64, burst int) *Limiter { return newLimiter(rps, burst, 10000, time.Now) }
func newLimiter(rps float64, burst, max int, now func() time.Time) *Limiter {
	return &Limiter{buckets: map[string]*bucket{}, subjects: make(map[[sha256.Size]byte]string), rps: rate.Limit(rps), burst: burst, max: max, now: now}
}
func remoteIP(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err == nil {
		return host
	}
	return addr
}
func (l *Limiter) reserve(key string) (*rate.Reservation, time.Time, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= l.max {
			for k, candidate := range l.buckets {
				if now.Sub(candidate.last) > 10*time.Minute {
					delete(l.buckets, k)
				}
			}
			if len(l.buckets) >= l.max {
				return nil, now, time.Second
			}
		}
		b = &bucket{l: rate.NewLimiter(l.rps, l.burst)}
		l.buckets[key] = b
	}
	b.last = now
	r := b.l.ReserveN(now, 1)
	if !r.OK() {
		return nil, now, time.Second
	}
	if delay := r.DelayFrom(now); delay > 0 {
		r.CancelAt(now)
		return nil, now, delay
	}
	return r, now, 0
}
func (l *Limiter) allow(key string) (bool, time.Duration) {
	r, _, wait := l.reserve(key)
	return r != nil, wait
}

// AllowSubject charges one request against the configured subject bucket.
func (l *Limiter) AllowSubject(subject string) (bool, time.Duration) {
	if l == nil || subject == "" {
		return true, 0
	}
	return l.allow("sub:" + subject)
}

// AllowAnonymousIP charges one anonymous request to the connection IP bucket.
func (l *Limiter) AllowAnonymousIP(w http.ResponseWriter, r *http.Request) bool {
	if l == nil {
		return true
	}
	if ok, wait := l.allow("ip:" + remoteIP(r.RemoteAddr)); !ok {
		rateLimited(w, wait)
		return false
	}
	return true
}

// available reports whether key still has a token, without consuming it.
func (l *Limiter) available(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		return true, 0
	}
	if tokens := b.l.TokensAt(l.now()); tokens < 1 {
		return false, time.Duration((1 - tokens) / float64(l.rps) * float64(time.Second))
	}
	return true, 0
}
func (l *Limiter) Middleware(v *Verifier, next http.Handler, requireAdmin bool) http.Handler {
	return l.middleware(v, next, requireAdmin, nil)
}
func (l *Limiter) MiddlewareAudit(v *Verifier, next http.Handler, requireAdmin bool, denied func(*http.Request, string, int)) http.Handler {
	return l.middleware(v, next, requireAdmin, denied)
}
func (l *Limiter) middleware(v *Verifier, next http.Handler, requireAdmin bool, denied func(*http.Request, string, int)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe := (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.URL.Path == "/healthz" || r.URL.Path == "/readyz")
		if probe || v.cfg.Disabled {
			v.Middleware(next, requireAdmin).ServeHTTP(w, r)
			return
		}
		ip := remoteIP(r.RemoteAddr)
		values := r.Header.Values("Authorization")
		if len(values) == 0 {
			// Anonymous public traffic is charged directly by IP.
			if ok, wait := l.allow("ip:" + ip); !ok {
				rateLimited(w, wait)
				return
			}
		}
		// Reserve before verification so concurrent failures cannot overspend.
		var failure *rate.Reservation
		var reservedAt time.Time
		if len(values) > 0 {
			var wait time.Duration
			failure, reservedAt, wait = l.reserve("fail:" + ip)
			if failure == nil {
				rateLimited(w, wait)
				return
			}
		}
		var id Identity
		var verifyErr error
		if len(values) == 1 {
			scheme, token, ok := strings.Cut(values[0], " ")
			token = strings.TrimLeft(token, " ")
			if ok && strings.EqualFold(scheme, "Bearer") && token != "" && !strings.ContainsAny(token, " \t\r\n,") {
				hash := sha256.Sum256([]byte(token))
				if subject := l.cachedSubject(hash); subject != "" {
					if ok, wait := l.available("sub:" + subject); !ok {
						l.cancel(failure, reservedAt)
						rateLimited(w, wait)
						return
					}
				}
				id, verifyErr = v.Verify(r.Context(), token)
				if verifyErr == nil {
					l.rememberSubject(hash, id.Subject)
				}
			} else {
				verifyErr = errors.New("invalid authorization")
			}
		} else if len(values) > 1 {
			verifyErr = errors.New("invalid authorization")
		}
		if failure != nil && verifyErr == nil {
			l.cancel(failure, reservedAt)
			if ok, wait := l.allow("sub:" + id.Subject); !ok {
				rateLimited(w, wait)
				return
			}
		}
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, r) })
		wrapped := v.middleware(h, requireAdmin, func(req *http.Request, actor string, status int) {
			if denied != nil {
				denied(req, actor, status)
			}
		})
		r = r.WithContext(context.WithValue(r.Context(), attemptKey{}, attempt{id: id, err: verifyErr, checked: len(values) > 0}))
		wrapped.ServeHTTP(w, r)
	})
}
func rateLimited(w http.ResponseWriter, d time.Duration) {
	seconds := int(d.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	httpx.WriteProblem(w, http.StatusTooManyRequests, "Too Many Requests")
}

func (l *Limiter) cancel(reservation *rate.Reservation, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	reservation.CancelAt(at)
}

func (l *Limiter) cachedSubject(hash [sha256.Size]byte) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.subjects[hash]
}

// Remember only verified subjects. The cache is consulted solely to reject
// over-budget requests; every admitted request still verifies its token.
func (l *Limiter) rememberSubject(hash [sha256.Size]byte, subject string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.subjects[hash]; !exists && len(l.subjects) >= 1024 {
		for key := range l.subjects {
			delete(l.subjects, key)
			break
		}
	}
	l.subjects[hash] = subject
}
