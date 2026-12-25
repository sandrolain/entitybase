package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

var meter = otel.Meter("github.com/sandrolain/entitybase")

var (
	queryDuration, _        = meter.Float64Histogram("entitybase.query.duration", metric.WithUnit("s"))
	unknownKidRefresh, _    = meter.Int64Counter("entitybase.auth.jwks.unknown_kid_refresh")
	accessDenied, _         = meter.Int64Counter("entitybase.access.denied")
	registrySwapDuration, _ = meter.Float64Histogram("entitybase.registry.swap.duration", metric.WithUnit("s"))
	webhookDeliveries, _    = meter.Int64Counter("entitybase.webhook.deliveries")
	webhookPending, _       = meter.Int64Gauge("entitybase.webhook.pending", metric.WithDescription("Webhook deliveries waiting for delivery"))
)

func RecordQuery(ctx context.Context, entity string, search bool, d time.Duration) {
	queryDuration.Record(ctx, d.Seconds(), metric.WithAttributes(attribute.String("entity", entity), attribute.Bool("search", search)))
}
func RecordUnknownKIDRefresh(ctx context.Context, result string) {
	unknownKidRefresh.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}
func RecordAccessDenied(ctx context.Context, entity, operation string, status int) {
	accessDenied.Add(ctx, 1, metric.WithAttributes(attribute.String("entity", entity), attribute.String("operation", operation), attribute.Int("status", status)))
}
func RecordRegistrySwap(ctx context.Context, d time.Duration) {
	registrySwapDuration.Record(ctx, d.Seconds())
}
func RecordWebhookDelivery(ctx context.Context, entity, result string) {
	webhookDeliveries.Add(ctx, 1, metric.WithAttributes(attribute.String("entity", entity), attribute.String("result", result)))
}
func RecordWebhookPending(ctx context.Context, count int64) { webhookPending.Record(ctx, count) }

const serviceName = "entitybase"

// Config selects the OTLP gRPC collector. An empty Endpoint disables export.
type Config struct {
	Endpoint string
	Insecure bool
	Headers  map[string]string
	Version  string
}

// Telemetry holds the logger and the providers created by Start.
type Telemetry struct {
	// Logger writes JSON to stderr and, when export is enabled, to the collector.
	Logger    *slog.Logger
	shutdowns []func(context.Context) error
}

// Shutdown flushes and stops every provider.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	var errs []error
	for _, shutdown := range t.shutdowns {
		errs = append(errs, shutdown(ctx))
	}
	return errors.Join(errs...)
}

// Start installs the global providers. It does not wait for the collector.
func Start(ctx context.Context, c Config) (*Telemetry, error) {
	stderr := slog.NewJSONHandler(os.Stderr, nil)
	t := &Telemetry{Logger: slog.New(stderr)}
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	if c.Endpoint == "" {
		return t, nil
	}
	// Export failures go to stderr only, so they cannot feed the log exporter.
	errorLog := slog.New(stderr)
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		errorLog.Warn("telemetry export failed", "error", err)
	}))

	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		serviceNameAttr(serviceName), serviceVersionAttr(c.Version)))
	if err != nil {
		return nil, fmt.Errorf("telemetry resource: %w", err)
	}

	traceOpts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(c.Endpoint), otlptracegrpc.WithHeaders(c.Headers)}
	metricOpts := []otlpmetricgrpc.Option{otlpmetricgrpc.WithEndpoint(c.Endpoint), otlpmetricgrpc.WithHeaders(c.Headers)}
	logOpts := []otlploggrpc.Option{otlploggrpc.WithEndpoint(c.Endpoint), otlploggrpc.WithHeaders(c.Headers)}
	if c.Insecure {
		traceOpts = append(traceOpts, otlptracegrpc.WithInsecure())
		metricOpts = append(metricOpts, otlpmetricgrpc.WithInsecure())
		logOpts = append(logOpts, otlploggrpc.WithInsecure())
	}

	fail := func(signal string, err error) (*Telemetry, error) {
		return nil, errors.Join(fmt.Errorf("telemetry %s exporter: %w", signal, err), t.Shutdown(ctx))
	}
	traces, err := otlptracegrpc.New(ctx, traceOpts...)
	if err != nil {
		return fail("trace", err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(traces), sdktrace.WithResource(res))
	t.shutdowns = append(t.shutdowns, tp.Shutdown)

	metrics, err := otlpmetricgrpc.New(ctx, metricOpts...)
	if err != nil {
		return fail("metric", err)
	}
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(metrics)), sdkmetric.WithResource(res))
	t.shutdowns = append(t.shutdowns, mp.Shutdown)

	logs, err := otlploggrpc.New(ctx, logOpts...)
	if err != nil {
		return fail("log", err)
	}
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(logs)), sdklog.WithResource(res))
	t.shutdowns = append(t.shutdowns, lp.Shutdown)

	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	t.Logger = slog.New(slog.NewMultiHandler(stderr, otelslog.NewHandler(serviceName, otelslog.WithLoggerProvider(lp))))
	return t, nil
}
