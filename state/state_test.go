package state

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/m-mizutani/gt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.ymotongpoo.com/pbt"
)

type testProvider struct {
	*sdktrace.TracerProvider
	exporter *tracetest.InMemoryExporter
	mu       sync.Mutex
	flushes  int
	shutdown bool
}

func newTestProvider(attrs map[string]string) *testProvider {
	resourceAttrs := make([]attribute.KeyValue, 0, len(attrs))
	for key, value := range attrs {
		resourceAttrs = append(resourceAttrs, attribute.String(key, value))
	}
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(resource.NewSchemaless(resourceAttrs...)),
		sdktrace.WithSyncer(exporter),
	)
	return &testProvider{TracerProvider: provider, exporter: exporter}
}

func (p *testProvider) ForceFlush(ctx context.Context) error {
	p.mu.Lock()
	p.flushes++
	p.mu.Unlock()
	return p.TracerProvider.ForceFlush(ctx)
}

func (p *testProvider) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	p.shutdown = true
	p.mu.Unlock()
	return p.TracerProvider.Shutdown(ctx)
}

func TestRootSnapshotsResourceAndChildrenCopyAttributes(t *testing.T) {
	var providers []*testProvider
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		provider := newTestProvider(attrs)
		providers = append(providers, provider)
		return provider, nil
	})
	gt.NoError(t, manager.AppendResourceAttributes("service.name worker-a\n")).Required()

	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	gt.String(t, root.ResourceAttributes()).Equal("service.name worker-a\n")
	gt.NoError(t, root.AppendAttributes("zeta parent\nalpha shared\n")).Required()

	child, err := root.StartChild()
	gt.NoError(t, err).Required()
	gt.NoError(t, child.AppendAttributes("beta child\n")).Required()
	gt.NoError(t, root.AppendAttributes("zeta changed\n")).Required()
	gt.String(t, child.Attributes()).Equal("alpha shared\nbeta child\nzeta parent\n")

	gt.NoError(t, manager.AppendResourceAttributes("service.name worker-b\n")).Required()
	secondRoot, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	gt.String(t, secondRoot.ResourceAttributes()).Equal("service.name worker-b\n")
	gt.String(t, root.ResourceAttributes()).Equal("service.name worker-a\n")

	gt.NoError(t, root.Close(context.Background())).Required()
	gt.Value(t, providers[0].flushes).Equal(1)
	gt.Value(t, providers[0].shutdown).Equal(false)
	gt.NoError(t, child.Close(context.Background())).Required()
	gt.Value(t, providers[0].flushes).Equal(2)
	gt.Value(t, providers[0].shutdown).Equal(true)
	gt.NoError(t, secondRoot.Close(context.Background())).Required()
}

func TestTraceparentAndSpanName(t *testing.T) {
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		return newTestProvider(attrs), nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()

	const incoming = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	gt.NoError(t, root.SetTraceparent(incoming)).Required()
	child, err := root.StartChild()
	gt.NoError(t, err).Required()
	gt.NoError(t, child.SetSpanName("fetch data")).Required()
	before := child.TraceControl()
	gt.String(t, before).Contains("name fetch data\n")
	gt.String(t, before).Contains("traceparent 00-0123456789abcdef0123456789abcdef-")
	gt.Error(t, child.WriteTraceControl("name partial\ntraceparent invalid\n"))
	gt.String(t, child.TraceControl()).Equal(before)
	gt.Error(t, child.SetTraceparent(incoming))
	gt.Error(t, root.SetTraceparent("invalid"))
	gt.NoError(t, root.SetSpanName("ignored")).Required()
	gt.String(t, root.TraceControl()).Contains("traceparent " + incoming + "\n")

	gt.NoError(t, child.Close(context.Background())).Required()
	gt.NoError(t, root.Close(context.Background())).Required()
}

func TestNewRootReturnsProviderFactoryError(t *testing.T) {
	want := fmt.Errorf("provider setup failed")
	manager := NewManager(func(map[string]string) (Provider, error) {
		return nil, want
	})
	_, err := manager.NewRoot()
	gt.Error(t, err).Is(want)
}

func TestTraceConfigIsAppliedAtSpanStart(t *testing.T) {
	var provider *testProvider
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		provider = newTestProvider(attrs)
		return provider, nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	var config TraceConfig
	gt.NoError(t, config.Write("name configured\ntraceparent 00-0123456789abcdef0123456789abcdef-0123456789abcdef-01\n")).Required()
	gt.Error(t, config.Write("name wrong\ntraceparent invalid\n")).Is(ErrInvalidInput)
	child, err := root.StartChildWithConfig(config)
	gt.NoError(t, err).Required()
	gt.NoError(t, child.Close(context.Background())).Required()
	spans := provider.exporter.GetSpans()
	gt.Array(t, spans).Length(1)
	if len(spans) == 1 {
		gt.String(t, spans[0].Name).Equal("configured")
		gt.String(t, spans[0].Parent.TraceID().String()).Equal("0123456789abcdef0123456789abcdef")
		gt.String(t, spans[0].Parent.SpanID().String()).Equal("0123456789abcdef")
	}
	gt.NoError(t, root.Close(context.Background())).Required()
}

func TestAttributeFormatIsSorted(t *testing.T) {
	pbt.Check(t, func(pt *pbt.T) {
		n := pbt.IntRange(1, 25).Draw(pt, "count")
		var input strings.Builder
		attrs := make(map[string]string, n)
		keys := make([]string, n)
		for i := range n {
			key := fmt.Sprintf("key-%03d", i)
			value := fmt.Sprintf("value-%d", pbt.Int().Draw(pt, key))
			attrs[key] = value
			keys[i] = key
			fmt.Fprintf(&input, "%s %s\n", key, value)
		}
		sort.Strings(keys)

		parsed, err := parseAttributes(input.String())
		if err != nil {
			pt.Fatalf("parse generated attributes: %v", err)
		}
		var expected strings.Builder
		for _, key := range keys {
			fmt.Fprintf(&expected, "%s %s\n", key, attrs[key])
		}
		if got, want := formatAttributes(parsed), expected.String(); got != want {
			pt.Fatalf("formatted attributes = %q, want %q", got, want)
		}
	})
}
