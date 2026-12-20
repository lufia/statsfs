package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/trace"
)

type logRecord struct {
	Body       string
	Severity   log.Severity
	TraceID    string
	SpanID     string
	Attributes []map[string]string
	Resource   map[string]string
}

func checkLogs(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read logs: %w", err)
	}
	var records []logRecord
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var document json.RawMessage
		if err := decoder.Decode(&document); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("decode logs: %w", err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(document, &fields); err != nil {
			return fmt.Errorf("decode log document: %w", err)
		}
		if _, ok := fields["Body"]; !ok {
			continue
		}
		var record logRecord
		if err := json.Unmarshal(document, &record); err != nil {
			return fmt.Errorf("decode log record: %w", err)
		}
		records = append(records, record)
	}
	if len(records) != 3 {
		return fmt.Errorf("got %d log records, want 3", len(records))
	}

	want := map[string]log.Severity{
		"integration info\n":       log.SeverityInfo1,
		"integration error\n":      log.SeverityError1,
		"child integration info\n": log.SeverityInfo1,
	}
	spanIDs := make(map[string]string)
	for _, record := range records {
		if expected, ok := want[record.Body]; !ok || record.Severity != expected {
			return fmt.Errorf("unexpected log body/severity: %q / %v", record.Body, record.Severity)
		}
		delete(want, record.Body)
		spanID, err := trace.SpanIDFromHex(record.SpanID)
		if record.TraceID != "0123456789abcdef0123456789abcdef" || err != nil || !spanID.IsValid() {
			return fmt.Errorf("log %q has unexpected trace context: %q/%q",
				record.Body, record.TraceID, record.SpanID)
		}
		group := "parent"
		if record.Body == "child integration info\n" {
			group = "child"
		}
		if previous := spanIDs[group]; previous != "" && previous != record.SpanID {
			return fmt.Errorf("log %q has inconsistent span ID: %q", record.Body, record.SpanID)
		}
		spanIDs[group] = record.SpanID
		attrs := make(map[string]string)
		for _, attribute := range record.Attributes {
			for key, value := range attribute {
				attrs[key] = value
			}
		}
		if attrs["alpha"] != "shared" || attrs["zeta"] != "parent" {
			return fmt.Errorf("log %q has unexpected attributes: %v", record.Body, attrs)
		}
		if group == "child" && attrs["child.value"] != "before-start" {
			return fmt.Errorf("log %q has unexpected child attributes: %v", record.Body, attrs)
		}
		if record.Resource["service.name"] != "worker-a" {
			return fmt.Errorf("log %q has unexpected resource: %v", record.Body, record.Resource)
		}
	}
	if len(want) != 0 || spanIDs["parent"] == "" || spanIDs["child"] == "" || spanIDs["parent"] == spanIDs["child"] {
		return fmt.Errorf("missing logs or unexpected parent/child span IDs: %v", spanIDs)
	}
	fmt.Println("Validated logs")
	return nil
}
