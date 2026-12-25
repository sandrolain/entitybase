package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestOperationalMetricsWithManualReader(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	otel.SetMeterProvider(provider)
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	ctx := context.Background()
	RecordQuery(ctx, "notes", true, 250*time.Millisecond)
	RecordUnknownKIDRefresh(ctx, "ok")
	RecordAccessDenied(ctx, "notes", "read", 403)
	RecordRegistrySwap(ctx, 10*time.Millisecond)
	RecordWebhookDelivery(ctx, "notes", "success")
	RecordWebhookPending(ctx, 42)

	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"entitybase.query.duration":                false,
		"entitybase.auth.jwks.unknown_kid_refresh": false,
		"entitybase.access.denied":                 false,
		"entitybase.registry.swap.duration":        false,
		"entitybase.webhook.deliveries":            false,
		"entitybase.webhook.pending":               false,
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if _, ok := want[m.Name]; ok {
				want[m.Name] = true
			}
			if m.Name == "entitybase.webhook.pending" {
				g, ok := m.Data.(metricdata.Gauge[int64])
				if !ok || len(g.DataPoints) != 1 || g.DataPoints[0].Value != 42 || len(g.DataPoints[0].Attributes.ToSlice()) != 0 {
					t.Errorf("pending gauge data = %#v", m.Data)
				}
			}
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("metric %q was not collected", name)
		}
	}
}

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
