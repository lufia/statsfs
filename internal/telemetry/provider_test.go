package telemetry

import (
	"context"
	"testing"

	"github.com/m-mizutani/gt"
	"go.opentelemetry.io/otel/attribute"
)

func TestResourceFromEnv(t *testing.T) {
	t.Setenv("OTEL_SERVICE_NAME", "statsfs-env")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment=test,region=us-east")

	otelResource, err := newResource(context.Background(), map[string]string{
		"service.name": "statsfs-attr",
	})
	gt.NoError(t, err).Required()

	attrs := otelResource.Attributes()
	gt.Array(t, attrs).Has(attribute.String("service.name", "statsfs-attr"))
	gt.Array(t, attrs).Has(attribute.String("deployment.environment", "test"))
	gt.Array(t, attrs).Has(attribute.String("region", "us-east"))
}

func TestResourceWithoutExplicitOverride(t *testing.T) {
	t.Setenv("OTEL_SERVICE_NAME", "statsfs-env")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment=test")

	otelResource, err := newResource(context.Background(), nil)
	gt.NoError(t, err).Required()

	attrs := otelResource.Attributes()
	gt.Array(t, attrs).Has(attribute.String("service.name", "statsfs-env"))
	gt.Array(t, attrs).Has(attribute.String("deployment.environment", "test"))
}

func TestResourceWithPartiallyInvalidEnvironment(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "invalid-entry,region=us-east")

	otelResource, err := newResource(context.Background(), nil)
	gt.NoError(t, err).Required()

	attrs := otelResource.Attributes()
	gt.Array(t, attrs).Has(attribute.String("region", "us-east"))
}
