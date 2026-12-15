package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: check.go TRACE CLONE")
		os.Exit(2)
	}
	if err := checkTrace(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := checkClone(os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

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
		var span spanData
		if err := decoder.Decode(&span); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("decode trace: %w", err)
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
	fmt.Printf("Validated traces:\n%s", data)
	return nil
}

func checkClone(path string) (err error) {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open clone: %w", err)
	}
	defer func() {
		err = errors.Join(err, file.Close())
	}()
	var id strings.Builder
	buf := make([]byte, 1)
	for {
		n, readErr := file.Read(buf)
		if n > 0 {
			id.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read clone: %w", readErr)
		}
	}
	value := id.String()
	number := strings.TrimSuffix(value, "\n")
	if !strings.HasSuffix(value, "\n") || number == "" || number[0] == '0' ||
		strings.Trim(number, "0123456789") != "" {
		return fmt.Errorf("unexpected clone ID: %q", value)
	}
	if n, err := file.Read(buf); n != 0 || err != io.EOF {
		return fmt.Errorf("clone did not return EOF: n=%d err=%v", n, err)
	}
	return nil
}
