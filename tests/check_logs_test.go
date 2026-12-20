package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutlog"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/trace"
)

func TestCheckLogsConsoleOutput(t *testing.T) {
	var output bytes.Buffer
	exporter, err := stdoutlog.New(stdoutlog.WithWriter(&output))
	if err != nil {
		t.Fatal(err)
	}
	provider := sdklog.NewLoggerProvider(
		sdklog.WithResource(resource.NewSchemaless(attribute.String("service.name", "worker-a"))),
		sdklog.WithProcessor(sdklog.NewSimpleProcessor(exporter)),
	)
	logger := provider.Logger("github.com/lufia/statsfs")
	traceID, err := trace.TraceIDFromHex("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	parentID, err := trace.SpanIDFromHex("0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	childID, err := trace.SpanIDFromHex("fedcba9876543210")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []struct {
		body     string
		severity log.Severity
		spanID   trace.SpanID
		child    bool
	}{
		{"integration info\n", log.SeverityInfo1, parentID, false},
		{"integration error\n", log.SeverityError1, parentID, false},
		{"child integration info\n", log.SeverityInfo1, childID, true},
	} {
		ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: traceID, SpanID: entry.spanID, TraceFlags: trace.FlagsSampled,
		}))
		var record log.Record
		record.SetBody(attribute.StringValue(entry.body))
		record.SetSeverity(entry.severity)
		record.AddAttributes(attribute.String("alpha", "shared"), attribute.String("zeta", "parent"))
		if entry.child {
			record.AddAttributes(attribute.String("child.value", "before-start"))
		}
		logger.Emit(ctx, record)
	}
	if err := provider.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		output  string
		wantErr bool
	}{
		{"console output", output.String(), false},
		{"wrong severity", strings.Replace(output.String(), `"Severity":17`, `"Severity":9`, 1), true},
		{"missing trace context", strings.ReplaceAll(output.String(), `"SpanID":"0123456789abcdef"`, `"SpanID":"0000000000000000"`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "logs.json")
			if err := os.WriteFile(path, []byte(tc.output), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := checkLogs(path); (err != nil) != tc.wantErr {
				t.Fatalf("checkLogs() error = %v, want error %v", err, tc.wantErr)
			}
		})
	}
}
