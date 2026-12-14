package telemetry

import (
	"context"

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
	resourceAttributes := make([]attribute.KeyValue, 0, len(attributes))
	for key, value := range attributes {
		resourceAttributes = append(resourceAttributes, attribute.String(key, value))
	}
	return sdktrace.NewTracerProvider(
		sdktrace.WithResource(resource.NewSchemaless(resourceAttributes...)),
		sdktrace.WithBatcher(exporter),
	), nil
}
