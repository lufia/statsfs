package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/m-mizutani/gt"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	otelLog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.ymotongpoo.com/pbt"
)

type testProvider struct {
	*sdktrace.TracerProvider
	logs        *sdklog.LoggerProvider
	exporter    *tracetest.InMemoryExporter
	logExporter *testLogExporter
	mu          sync.Mutex
	flushes     int
	shutdown    bool
}

type testLogExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (e *testLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range records {
		e.records = append(e.records, records[i].Clone())
	}
	return nil
}

func (e *testLogExporter) ForceFlush(context.Context) error { return nil }
func (e *testLogExporter) Shutdown(context.Context) error   { return nil }

func (e *testLogExporter) Records() []sdklog.Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]sdklog.Record(nil), e.records...)
}

func newTestProvider(attrs map[string]string) *testProvider {
	resourceAttrs := make([]attribute.KeyValue, 0, len(attrs))
	for key, value := range attrs {
		resourceAttrs = append(resourceAttrs, attribute.String(key, value))
	}
	exporter := tracetest.NewInMemoryExporter()
	logExporter := &testLogExporter{}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(resource.NewSchemaless(resourceAttrs...)),
		sdktrace.WithSyncer(exporter),
	)
	logProvider := sdklog.NewLoggerProvider(
		sdklog.WithResource(resource.NewSchemaless(resourceAttrs...)),
		sdklog.WithProcessor(sdklog.NewSimpleProcessor(logExporter)),
	)
	return &testProvider{
		TracerProvider: provider,
		logs:           logProvider,
		exporter:       exporter,
		logExporter:    logExporter,
	}
}

func (p *testProvider) Logger(name string, options ...otelLog.LoggerOption) otelLog.Logger {
	return p.logs.Logger(name, options...)
}

func (p *testProvider) ForceFlush(ctx context.Context) error {
	p.mu.Lock()
	p.flushes++
	p.mu.Unlock()
	return errors.Join(p.TracerProvider.ForceFlush(ctx), p.logs.ForceFlush(ctx))
}

func (p *testProvider) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	p.shutdown = true
	p.mu.Unlock()
	return errors.Join(p.TracerProvider.Shutdown(ctx), p.logs.Shutdown(ctx))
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
	gt.String(t, root.TraceControl()).Equal("status initial failure\n")
	child, err := root.Clone()
	gt.NoError(t, err).Required()
	gt.String(t, child.TraceControl()).Equal("")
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

func TestWriteLogBodySeverityAndTraceContext(t *testing.T) {
	provider := newTestProvider(nil)
	manager := NewManager(func(map[string]string) (Provider, error) {
		return provider, nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	gt.NoError(t, root.WriteTraceControl("start request\n")).Required()

	const message = "request failed\n"
	gt.NoError(t, root.WriteLog(message, otelLog.SeverityInfo1)).Required()
	gt.NoError(t, root.WriteLog(message, otelLog.SeverityError1)).Required()

	records := provider.logExporter.Records()
	gt.Array(t, records).Length(2)
	if len(records) == 2 {
		for i, severity := range []otelLog.Severity{otelLog.SeverityInfo1, otelLog.SeverityError1} {
			gt.String(t, records[i].Body().AsString()).Equal(message)
			gt.Value(t, records[i].Severity()).Equal(severity)
			gt.Value(t, records[i].TraceID()).Equal(root.span.SpanContext().TraceID())
			gt.Value(t, records[i].SpanID()).Equal(root.span.SpanContext().SpanID())
		}
	}

	gt.NoError(t, root.Close(context.Background())).Required()
	gt.Error(t, root.WriteLog("after close", otelLog.SeverityInfo1)).Is(ErrClosed)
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
	gt.NoError(t, root.AppendAttributes("component parent\n")).Required()
	gt.NoError(t, root.WriteTraceControl("start parent\n")).Required()
	gt.String(t, root.TraceControl()).Equal("name parent\ntraceparent 00-" +
		root.span.SpanContext().TraceID().String() + "-" + root.span.SpanContext().SpanID().String() + "-01\n")
	gt.Error(t, root.WriteTraceControl("start\n")).Is(ErrInvalidInput)
	gt.Error(t, root.WriteTraceControl("traceparent "+incoming+"\n")).Is(ErrInvalidInput)
	child, err := root.Clone()
	gt.NoError(t, err).Required()
	gt.String(t, child.TraceControl()).Equal("traceparent 00-" +
		root.span.SpanContext().TraceID().String() + "-" + root.span.SpanContext().SpanID().String() + "-01\n")
	gt.Error(t, child.WriteTraceControl("stop\n")).Is(ErrInvalidInput)
	gt.NoError(t, child.AppendAttributes("child.value configured-before-start\n")).Required()
	gt.NoError(t, child.WriteTraceControl("start fetch data\n")).Required()
	gt.String(t, child.TraceControl()).Contains("name fetch data\n")
	parentSpan := root.span.SpanContext()
	beforeStop := child.TraceControl()
	gt.NoError(t, child.WriteTraceControl("stop\n")).Required()
	gt.String(t, child.TraceControl()).Equal(beforeStop)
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

func TestTraceControlLifecycle(t *testing.T) {
	manager := NewManager(func(attrs map[string]string) (Provider, error) {
		return newTestProvider(attrs), nil
	})
	root, err := manager.NewRoot()
	gt.NoError(t, err).Required()
	gt.String(t, root.TraceControl()).Equal("")
	gt.Error(t, root.WriteTraceControl("stop\n")).Is(ErrInvalidInput)
	gt.Error(t, root.WriteTraceControl("start \n")).Is(ErrInvalidInput)
	gt.String(t, root.TraceControl()).Equal("")

	gt.NoError(t, root.WriteTraceControl("start test span\n")).Required()
	gt.String(t, root.TraceControl()).Contains("name test span\n")
	beforeStop := root.TraceControl()
	gt.NoError(t, root.WriteTraceControl("stop\n")).Required()
	gt.String(t, root.TraceControl()).Equal(beforeStop)
	gt.Error(t, root.WriteTraceControl("start\n")).Is(ErrInvalidInput)
	gt.String(t, root.TraceControl()).Equal(beforeStop)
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
	gt.NoError(t, root.WriteTraceControl("start later-parent\n")).Required()
	gt.NoError(t, child.WriteTraceControl("start configured\n")).Required()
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
