// usr/bin/env go run "$0" "$@"; exit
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
	var span struct {
		Name       string
		Parent     struct{ TraceID, SpanID string }
		Attributes []map[string]string
		Resource   map[string]string
	}
	if err := json.Unmarshal(data, &span); err != nil {
		return fmt.Errorf("decode trace: %w", err)
	}
	if span.Name != "integration test" ||
		span.Parent.TraceID != "fedcba9876543210fedcba9876543210" ||
		span.Parent.SpanID != "fedcba9876543210" {
		return fmt.Errorf("unexpected span name or parent: %s", data)
	}
	attrs := make(map[string]string)
	for _, item := range span.Attributes {
		for key, value := range item {
			attrs[key] = value
		}
	}
	if attrs["alpha"] != "shared" || attrs["zeta"] != "parent" ||
		span.Resource["service.name"] != "worker-a" {
		return fmt.Errorf("unexpected span attributes or resource: %s", data)
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, data, "", "  "); err != nil {
		return fmt.Errorf("format trace: %w", err)
	}
	fmt.Printf("Validated trace:\n%s\n", formatted.Bytes())
	return nil
}

func checkClone(path string) (err error) {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open clone: %w", err)
	}
	defer func() {
		err = errors.Join(err, file.Close())
	}()
	if _, err := file.WriteString("name ignored\n"); err != nil {
		return fmt.Errorf("write clone: %w", err)
	}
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
	if value := id.String(); !strings.HasPrefix(value, "ctx-") || !strings.HasSuffix(value, "\n") {
		return fmt.Errorf("unexpected clone ID: %q", value)
	}
	if n, err := file.Read(buf); n != 0 || err != io.EOF {
		return fmt.Errorf("clone did not return EOF: n=%d err=%v", n, err)
	}
	return nil
}
