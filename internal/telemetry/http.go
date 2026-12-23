package telemetry

import (
	"context"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
)

func serviceNameAttr(v string) attribute.KeyValue    { return attribute.String("service.name", v) }
func serviceVersionAttr(v string) attribute.KeyValue { return attribute.String("service.version", v) }

type originalKey struct{}

// sensitiveHeaders would otherwise be copied into span attributes.
var sensitiveHeaders = []string{"User-Agent", "X-Forwarded-For", "Forwarded"}

// Instrument traces and measures next. The instrumentation sees a redacted copy
// of each request (no query string, no client supplied headers), while next
// receives the original values.
func Instrument(next http.Handler, operation string, opts ...otelhttp.Option) http.Handler {
	restore := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if original, ok := r.Context().Value(originalKey{}).(*http.Request); ok {
			restored := r.Clone(r.Context())
			restored.URL.RawQuery = original.URL.RawQuery
			for _, name := range sensitiveHeaders {
				if values, found := original.Header[name]; found {
					restored.Header[name] = values
				}
			}
			r = restored
		}
		next.ServeHTTP(w, r)
	})
	traced := otelhttp.NewHandler(restore, operation, opts...)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redacted := r.Clone(context.WithValue(r.Context(), originalKey{}, r))
		redacted.URL.RawQuery = ""
		redacted.RequestURI = redacted.URL.EscapedPath()
		for _, name := range sensitiveHeaders {
			redacted.Header.Del(name)
		}
		traced.ServeHTTP(w, redacted)
	})
}
