package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutmetric"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
)

func TestCheckMetricsConsoleOutput(t *testing.T) {
	var output bytes.Buffer
	exporter, err := stdoutmetric.New(stdoutmetric.WithWriter(&output))
	if err != nil {
		t.Fatal(err)
	}
	provider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(resource.NewSchemaless(attribute.String("service.name", "worker-a"))),
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter)),
	)
	meter := provider.Meter("github.com/lufia/statsfs")
	gauge, err := meter.Int64Gauge("sample.dice")
	if err != nil {
		t.Fatal(err)
	}
	counter, err := meter.Float64Counter("Requests")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	parent := metric.WithAttributes(attribute.String("alpha", "shared"), attribute.String("zeta", "parent"))
	child := metric.WithAttributes(attribute.String("alpha", "shared"), attribute.String("zeta", "parent"), attribute.String("child.value", "before-start"))
	gauge.Record(ctx, 3, parent)
	counter.Add(ctx, 1, parent)
	gauge.Record(ctx, 4, child)
	counter.Add(ctx, 2, child)
	if err := provider.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := provider.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := provider.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		output  string
		wantErr bool
	}{
		{"repeated exports", output.String(), false},
		{"wrong gauge", strings.ReplaceAll(output.String(), `"Value":4`, `"Value":5`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "metrics.json")
			if err := os.WriteFile(path, []byte(tc.output), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := checkMetrics(path); (err != nil) != tc.wantErr {
				t.Fatalf("checkMetrics() error = %v, want error %v\n%s", err, tc.wantErr, tc.output)
			}
		})
	}
}
