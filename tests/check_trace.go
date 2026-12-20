package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

func checkTrace(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read trace: %w", err)
	}
	type spanData struct {
		Name        string
		SpanContext struct{ TraceID, SpanID string }
		Parent      struct{ TraceID, SpanID string }
		Attributes  []map[string]string
		Resource    map[string]string
	}
	spans := make(map[string]spanData)
	decoder := json.NewDecoder(bytes.NewReader(data))
	for {
		var document json.RawMessage
		if err := decoder.Decode(&document); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("decode trace: %w", err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(document, &fields); err != nil {
			return fmt.Errorf("decode trace document: %w", err)
		}
		if _, ok := fields["SpanContext"]; !ok {
			continue
		}
		var span spanData
		if err := json.Unmarshal(document, &span); err != nil {
			return fmt.Errorf("decode span: %w", err)
		}
		if span.Name == "" {
			continue
		}
		if _, exists := spans[span.Name]; exists {
			return fmt.Errorf("duplicate span %q", span.Name)
		}
		spans[span.Name] = span
	}
	span, childExists := spans["integration test"]
	parent, parentExists := spans["parent span"]
	if len(spans) != 2 || !childExists || !parentExists ||
		parent.Parent.TraceID != "0123456789abcdef0123456789abcdef" ||
		parent.Parent.SpanID != "0123456789abcdef" ||
		span.Parent.TraceID != parent.SpanContext.TraceID ||
		span.Parent.SpanID != parent.SpanContext.SpanID {
		return fmt.Errorf("unexpected spans or parent relationships: %s", data)
	}
	attrs := make(map[string]string)
	for _, item := range span.Attributes {
		for key, value := range item {
			attrs[key] = value
		}
	}
	if attrs["alpha"] != "shared" || attrs["zeta"] != "parent" || attrs["child.value"] != "before-start" ||
		span.Resource["service.name"] != "worker-a" {
		return fmt.Errorf("unexpected span attributes or resource: %s", data)
	}
	fmt.Println("Validated traces")
	return nil
}
