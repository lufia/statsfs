package telemetry

import (
	"context"
	"errors"

	"go.opentelemetry.io/contrib/exporters/autoexport"
	"go.opentelemetry.io/otel/attribute"
	otelLog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/lufia/statsfs/state"
)

func NewProvider(attributes map[string]string) (state.Provider, error) {
	otelResource, err := newResource(context.Background(), attributes)
	if err != nil {
		return nil, err
	}
	spanExporter, err := autoexport.NewSpanExporter(context.Background())
	if err != nil {
		return nil, err
	}
	logExporter, err := autoexport.NewLogExporter(context.Background())
	if err != nil {
		return nil, errors.Join(err, spanExporter.Shutdown(context.Background()))
	}
	reader, err := autoexport.NewMetricReader(context.Background())
	if err != nil {
		return nil, errors.Join(err, spanExporter.Shutdown(context.Background()), logExporter.Shutdown(context.Background()))
	}
	return &provider{
		traces: sdktrace.NewTracerProvider(
			sdktrace.WithResource(otelResource),
			sdktrace.WithBatcher(spanExporter),
		),
		logs: sdklog.NewLoggerProvider(
			sdklog.WithResource(otelResource),
			sdklog.WithProcessor(sdklog.NewBatchProcessor(logExporter)),
		),
		metrics: sdkmetric.NewMeterProvider(
			sdkmetric.WithResource(otelResource),
			sdkmetric.WithReader(reader),
		),
	}, nil
}

type provider struct {
	traces  *sdktrace.TracerProvider
	logs    *sdklog.LoggerProvider
	metrics *sdkmetric.MeterProvider
}

func (p *provider) Tracer(name string, options ...trace.TracerOption) trace.Tracer {
	return p.traces.Tracer(name, options...)
}

func (p *provider) Logger(name string, options ...otelLog.LoggerOption) otelLog.Logger {
	return p.logs.Logger(name, options...)
}

func (p *provider) Meter(name string, options ...metric.MeterOption) metric.Meter {
	return p.metrics.Meter(name, options...)
}

func (p *provider) ForceFlush(ctx context.Context) error {
	return errors.Join(p.traces.ForceFlush(ctx), p.logs.ForceFlush(ctx), p.metrics.ForceFlush(ctx))
}

func (p *provider) Shutdown(ctx context.Context) error {
	return errors.Join(p.traces.Shutdown(ctx), p.logs.Shutdown(ctx), p.metrics.Shutdown(ctx))
}

func newResource(ctx context.Context, attributes map[string]string) (*resource.Resource, error) {
	resourceAttributes := make([]attribute.KeyValue, 0, len(attributes))
	for key, value := range attributes {
		resourceAttributes = append(resourceAttributes, attribute.String(key, value))
	}
	otelResource, err := resource.New(
		ctx,
		resource.WithFromEnv(),
		resource.WithAttributes(resourceAttributes...),
	)
	if errors.Is(err, resource.ErrPartialResource) {
		return otelResource, nil
	}
	return otelResource, err
}
