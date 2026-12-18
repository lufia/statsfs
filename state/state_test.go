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
	"go.opentelemetry.io/otel/codes"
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

	child, err := root.Clone()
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

func TestContextIDsAreNumeric(t *testing.T) {
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		return newTestProvider(attrs), nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	child, err := root.Clone()
	gt.NoError(t, err).Required()

	gt.String(t, root.ID()).Equal("0")
	gt.String(t, child.ID()).Equal("1")

	gt.NoError(t, child.Close(context.Background())).Required()
	gt.NoError(t, root.Close(context.Background())).Required()
}

func TestErrorStatus(t *testing.T) {
	var provider *testProvider
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		provider = newTestProvider(attrs)
		return provider, nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	gt.Error(t, root.WriteTraceControl("status\n")).Is(ErrInvalidInput)
	gt.Error(t, root.WriteTraceControl("status \n")).Is(ErrInvalidInput)
	gt.NoError(t, root.WriteTraceControl("status initial failure\n")).Required()
	gt.String(t, root.TraceControl()).Equal("state ready\nstatus initial failure\n")
	child, err := root.Clone()
	gt.NoError(t, err).Required()
	gt.String(t, child.TraceControl()).Equal("state ready\n")
	success, err := root.Clone()
	gt.NoError(t, err).Required()
	gt.NoError(t, root.WriteTraceControl("start\n")).Required()
	gt.NoError(t, child.WriteTraceControl("start\n")).Required()
	gt.NoError(t, success.WriteTraceControl("start\n")).Required()
	gt.NoError(t, child.WriteTraceControl("status connection failed\n")).Required()
	gt.NoError(t, child.WriteTraceControl("status connection timed out\n")).Required()
	gt.String(t, child.TraceControl()).Contains("status connection timed out\n")
	gt.NoError(t, child.WriteTraceControl("stop\n")).Required()
	gt.Error(t, child.WriteTraceControl("status too late\n")).Is(ErrInvalidInput)
	gt.NoError(t, success.WriteTraceControl("stop\n")).Required()
	gt.NoError(t, root.WriteTraceControl("stop\n")).Required()
	spans := provider.exporter.GetSpans()
	gt.Array(t, spans).Length(3)
	if len(spans) == 3 {
		gt.Value(t, spans[0].Status.Code).Equal(codes.Error)
		gt.String(t, spans[0].Status.Description).Equal("connection timed out")
		gt.Array(t, spans[0].Events).Length(0)
		gt.Value(t, spans[1].Status.Code).Equal(codes.Unset)
		gt.Value(t, spans[2].Status.Code).Equal(codes.Error)
		gt.String(t, spans[2].Status.Description).Equal("initial failure")
	}
	gt.NoError(t, child.Close(context.Background())).Required()
	gt.NoError(t, success.Close(context.Background())).Required()
	gt.NoError(t, root.Close(context.Background())).Required()
}

func TestTraceparentAndSpanName(t *testing.T) {
	var provider *testProvider
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		provider = newTestProvider(attrs)
		return provider, nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()

	const incoming = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	gt.NoError(t, root.WriteTraceControl("traceparent "+incoming+"\n")).Required()
	gt.NoError(t, root.WriteTraceControl("name parent\n")).Required()
	gt.NoError(t, root.AppendAttributes("component parent\n")).Required()
	gt.NoError(t, root.WriteTraceControl("start\n")).Required()
	gt.String(t, root.TraceControl()).Equal("name parent\nstate running\ntraceparent 00-" +
		root.span.SpanContext().TraceID().String() + "-" + root.span.SpanContext().SpanID().String() + "-01\n")
	gt.Error(t, root.WriteTraceControl("start\n")).Is(ErrInvalidInput)
	gt.Error(t, root.WriteTraceControl("traceparent "+incoming+"\n")).Is(ErrInvalidInput)
	child, err := root.Clone()
	gt.NoError(t, err).Required()
	gt.String(t, child.TraceControl()).Equal("state ready\ntraceparent 00-" +
		root.span.SpanContext().TraceID().String() + "-" + root.span.SpanContext().SpanID().String() + "-01\n")
	gt.Error(t, child.WriteTraceControl("stop\n")).Is(ErrInvalidInput)
	gt.NoError(t, child.WriteTraceControl("name fetch data\n")).Required()
	gt.NoError(t, child.AppendAttributes("child.value configured-before-start\n")).Required()
	gt.NoError(t, child.WriteTraceControl("start\n")).Required()
	gt.String(t, child.TraceControl()).Contains("name fetch data\n")
	parentSpan := root.span.SpanContext()
	beforeStop := child.TraceControl()
	gt.NoError(t, child.WriteTraceControl("stop\n")).Required()
	gt.String(t, child.TraceControl()).Equal(strings.Replace(beforeStop, "state running\n", "state stopped\n", 1))
	gt.Error(t, child.WriteTraceControl("stop\n")).Is(ErrInvalidInput)
	gt.Error(t, child.WriteTraceControl("start\n")).Is(ErrInvalidInput)
	gt.NoError(t, child.Close(context.Background())).Required()
	spans := provider.exporter.GetSpans()
	gt.Array(t, spans).Length(1)
	if len(spans) == 1 {
		gt.String(t, spans[0].Name).Equal("fetch data")
		gt.Value(t, spans[0].Parent.SpanID()).Equal(parentSpan.SpanID())
		gt.Array(t, spans[0].Attributes).Has(attribute.String("component", "parent"))
		gt.Array(t, spans[0].Attributes).Has(attribute.String("child.value", "configured-before-start"))
	}
	gt.NoError(t, root.WriteTraceControl("stop\n")).Required()
	gt.Array(t, provider.exporter.GetSpans()).Length(2)
	gt.NoError(t, root.Close(context.Background())).Required()
}

func TestTraceControlState(t *testing.T) {
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		return newTestProvider(attrs), nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	gt.String(t, root.TraceControl()).Equal("state ready\n")
	gt.Error(t, root.WriteTraceControl("state running\n")).Is(ErrInvalidInput)
	gt.Error(t, root.WriteTraceControl("stop\n")).Is(ErrInvalidInput)
	gt.String(t, root.TraceControl()).Equal("state ready\n")

	gt.NoError(t, root.WriteTraceControl("start\n")).Required()
	gt.String(t, root.TraceControl()).Contains("state running\n")
	gt.NoError(t, root.WriteTraceControl("stop\n")).Required()
	gt.String(t, root.TraceControl()).Contains("state stopped\n")
	gt.Error(t, root.WriteTraceControl("start\n")).Is(ErrInvalidInput)
	gt.String(t, root.TraceControl()).Contains("state stopped\n")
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

func TestCloneSnapshotsParentAndCloseStopsSpan(t *testing.T) {
	var provider *testProvider
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		provider = newTestProvider(attrs)
		return provider, nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	const incoming = "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	gt.NoError(t, root.WriteTraceControl("traceparent "+incoming+"\n")).Required()
	child, err := root.Clone()
	gt.NoError(t, err).Required()
	gt.NoError(t, root.WriteTraceControl("name later-parent\n")).Required()
	gt.NoError(t, root.WriteTraceControl("start\n")).Required()
	gt.NoError(t, child.WriteTraceControl("name configured\n")).Required()
	gt.NoError(t, child.WriteTraceControl("start\n")).Required()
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

func TestClosingUnstartedContextDoesNotExport(t *testing.T) {
	var provider *testProvider
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		provider = newTestProvider(attrs)
		return provider, nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	child, err := root.Clone()
	gt.NoError(t, err).Required()
	gt.NoError(t, child.Close(context.Background())).Required()
	gt.Array(t, provider.exporter.GetSpans()).Length(0)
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
