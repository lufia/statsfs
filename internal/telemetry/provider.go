package telemetry

import (
	"context"
	"errors"

	"go.opentelemetry.io/contrib/exporters/autoexport"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/lufia/statsfs/state"
)

func NewProvider(attributes map[string]string) (state.Provider, error) {
	exporter, err := autoexport.NewSpanExporter(context.Background())
	if err != nil {
		return nil, err
	}
	otelResource, err := newResource(context.Background(), attributes)
	if err != nil {
		return nil, err
	}
	return sdktrace.NewTracerProvider(
		sdktrace.WithResource(otelResource),
		sdktrace.WithBatcher(exporter),
	), nil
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
