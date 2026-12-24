package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestDisabled(t *testing.T) {
	tel, err := Start(context.Background(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := tel.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestUnreachableCollectorDoesNotBlock(t *testing.T) {
	start := time.Now()
	tel, err := Start(context.Background(), Config{Endpoint: "127.0.0.1:1", Insecure: true})
	if err != nil {
		t.Fatal(err)
	}
	tel.Logger.Info("hello")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// The flush fails; only the time it takes matters here.
	_ = tel.Shutdown(ctx)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("start and shutdown took %s", elapsed)
	}
}

func TestInstrumentRedactsSpans(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	var query, agent string
	h := Instrument(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		query, agent = r.URL.RawQuery, r.UserAgent()
	}), "test", otelhttp.WithTracerProvider(provider))

	r := httptest.NewRequest(http.MethodGet, "/items?token=querysecret", nil)
	r.Header.Set("User-Agent", "agentsecret")
	r.Header.Set("Authorization", "Bearer authsecret")
	r.Header.Set("X-Forwarded-For", "203.0.113.77")
	h.ServeHTTP(httptest.NewRecorder(), r)

	if query != "token=querysecret" || agent != "agentsecret" {
		t.Fatalf("handler lost request data: %q %q", query, agent)
	}
	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans=%d", len(spans))
	}
	for _, a := range spans[0].Attributes {
		for _, secret := range []string{"querysecret", "agentsecret", "authsecret", "203.0.113.77"} {
			if strings.Contains(a.Value.String(), secret) {
				t.Fatalf("attribute %s leaks %q", a.Key, secret)
			}
		}
	}
}

func TestInstrumentWriterUnwraps(t *testing.T) {
	h := Instrument(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, ok := w.(interface{ Unwrap() http.ResponseWriter }); !ok {
			t.Fatal("telemetry writer does not unwrap")
		}
	}), "test")
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}
