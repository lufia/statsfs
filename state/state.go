package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/lufia/try"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrClosed       = errors.New("context is closed")
)

const instrumentationScope = "github.com/lufia/statsfs"

type Provider interface {
	Tracer(name string, options ...trace.TracerOption) trace.Tracer
	Logger(name string, options ...log.LoggerOption) log.Logger
	Meter(name string, options ...metric.MeterOption) metric.Meter
	ForceFlush(context.Context) error
	Shutdown(context.Context) error
}

type ProviderFactory func(resourceAttributes map[string]string) (Provider, error)

type Manager struct {
	mu sync.Mutex

	resourceAttributes map[string]string
	providerFactory    ProviderFactory
	contexts           map[string]*Context
	nextID             uint64
}

type Context struct {
	mu sync.Mutex

	manager            *Manager
	id                 string
	provider           *providerState
	resourceAttributes map[string]string
	attributes         map[string]string
	parent             context.Context
	span               trace.Span
	spanName           string
	statusMessage      string
	stopped            bool
	closed             bool
	root               bool
}

type providerState struct {
	provider  Provider
	logger    log.Logger
	meter     metric.Meter
	metricsMu sync.RWMutex
	metrics   map[string]metricInstrument
	refs      int
}

func NewManager(factory ProviderFactory) *Manager {
	return &Manager{
		resourceAttributes: make(map[string]string),
		providerFactory:    factory,
		contexts:           make(map[string]*Context),
	}
}

func (m *Manager) AppendResourceAttributes(text string) error {
	attrs, err := parseAttributes(text)
	if err != nil {
		return err
	}
	m.mu.Lock()
	for key, value := range attrs {
		m.resourceAttributes[key] = value
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) ResourceAttributes() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return formatAttributes(m.resourceAttributes)
}

func (m *Manager) NewRoot() (*Context, error) {
	if m.providerFactory == nil {
		return nil, errors.New("provider factory is required")
	}
	cp, err := try.Handle()
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	resourceAttributes := cloneMap(m.resourceAttributes)
	m.mu.Unlock()

	provider := cp.Check1(m.providerFactory(cloneMap(resourceAttributes)))
	if provider == nil {
		return nil, errors.New("provider factory returned nil")
	}
	m.mu.Lock()
	id := fmt.Sprint(m.nextID)
	m.nextID++
	ps := &providerState{
		provider: provider,
		logger:   provider.Logger(instrumentationScope),
		meter:    provider.Meter(instrumentationScope),
		metrics:  make(map[string]metricInstrument),
		refs:     1,
	}
	root := &Context{
		manager:            m,
		id:                 id,
		provider:           ps,
		resourceAttributes: resourceAttributes,
		attributes:         make(map[string]string),
		parent:             context.Background(),
		root:               true,
	}
	m.contexts[id] = root
	m.mu.Unlock()
	return root, nil
}

func (c *Context) ID() string {
	return c.id
}

func (c *Context) ResourceAttributes() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return formatAttributes(c.resourceAttributes)
}

func (c *Context) Attributes() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return formatAttributes(c.attributes)
}

func (c *Context) AppendAttributes(text string) error {
	attrs, err := parseAttributes(text)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	for key, value := range attrs {
		c.attributes[key] = value
	}
	c.applyAttributesLocked()
	return nil
}

func (c *Context) WriteLog(message string, severity log.Severity) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if message == "" {
		return nil
	}

	ctx := c.parent
	if c.span != nil {
		ctx = trace.ContextWithSpan(ctx, c.span)
	}
	var record log.Record
	record.SetBody(attribute.StringValue(message))
	record.SetSeverity(severity)
	record.AddAttributes(toOTelAttributes(c.attributes)...)
	c.provider.logger.Emit(ctx, record)
	return nil
}

func (c *Context) Clone() (*Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}

	parent := c.parent
	if c.span != nil {
		parent = trace.ContextWithSpanContext(context.Background(), c.span.SpanContext())
	}
	attrs := cloneMap(c.attributes)

	m := c.manager
	m.mu.Lock()
	id := fmt.Sprint(m.nextID)
	m.nextID++
	c.provider.refs++
	child := &Context{
		manager:            m,
		id:                 id,
		provider:           c.provider,
		resourceAttributes: cloneMap(c.resourceAttributes),
		attributes:         attrs,
		parent:             parent,
	}
	m.contexts[id] = child
	m.mu.Unlock()
	return child, nil
}

func (c *Context) SetTraceparent(value string) error {
	parent, err := extractTraceparent(value)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if c.span != nil {
		return fmt.Errorf("%w: cannot change traceparent after span start", ErrInvalidInput)
	}
	c.parent = parent
	return nil
}

func (c *Context) SetSpanName(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if c.stopped {
		return fmt.Errorf("%w: span already stopped", ErrInvalidInput)
	}
	c.spanName = name
	if c.span != nil {
		c.span.SetName(name)
	}
	return nil
}

func (c *Context) TraceControl() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	var lines []string
	if c.spanName != "" {
		lines = append(lines, "name "+c.spanName)
	}
	if c.statusMessage != "" {
		lines = append(lines, "status "+c.statusMessage)
	}
	if c.span != nil {
		var carrier propagation.MapCarrier = make(propagation.MapCarrier)
		propagation.TraceContext{}.Inject(trace.ContextWithSpan(c.parent, c.span), carrier)
		if value := carrier.Get("traceparent"); value != "" {
			lines = append(lines, "traceparent "+value)
		}
	} else if spanContext := trace.SpanContextFromContext(c.parent); spanContext.IsValid() {
		carrier := make(propagation.MapCarrier)
		propagation.TraceContext{}.Inject(c.parent, carrier)
		if value := carrier.Get("traceparent"); value != "" {
			lines = append(lines, "traceparent "+value)
		}
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func (c *Context) WriteTraceControl(text string) error {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 1 {
		return fmt.Errorf("%w: expected one trace control command per write", ErrInvalidInput)
	}
	line := lines[0]
	key, value, hasValue := strings.Cut(line, " ")
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	switch key {
	case "name":
		if !hasValue || value == "" || c.stopped {
			return fmt.Errorf("%w: invalid name or stopped span", ErrInvalidInput)
		}
		c.spanName = value
		if c.span != nil {
			c.span.SetName(value)
		}
	case "traceparent":
		if !hasValue || value == "" || c.span != nil {
			return fmt.Errorf("%w: invalid traceparent or span already started", ErrInvalidInput)
		}
		parent, err := extractTraceparent(value)
		if err != nil {
			return err
		}
		c.parent = parent
	case "status":
		if !hasValue || value == "" || c.stopped {
			return fmt.Errorf("%w: invalid status or stopped span", ErrInvalidInput)
		}
		c.statusMessage = value
		if c.span != nil {
			c.span.SetStatus(codes.Error, value)
		}
	case "start":
		if c.span != nil || (hasValue && value == "") {
			return fmt.Errorf("%w: invalid start or span already started", ErrInvalidInput)
		}
		if hasValue {
			c.spanName = value
		}
		_, c.span = c.provider.provider.Tracer(instrumentationScope).Start(c.parent, c.spanName,
			trace.WithAttributes(toOTelAttributes(c.attributes)...))
		if c.statusMessage != "" {
			c.span.SetStatus(codes.Error, c.statusMessage)
		}
	case "stop":
		if hasValue || c.span == nil || c.stopped {
			return fmt.Errorf("%w: invalid stop or span not running", ErrInvalidInput)
		}
		c.span.End()
		c.stopped = true
	default:
		return fmt.Errorf("%w: unknown trace control command %q", ErrInvalidInput, key)
	}
	return nil
}

func (c *Context) Close(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	if c.span != nil && !c.stopped {
		c.span.End()
		c.stopped = true
	}
	c.mu.Unlock()

	m := c.manager
	m.mu.Lock()
	delete(m.contexts, c.id)
	c.provider.refs--
	last := c.provider.refs == 0
	m.mu.Unlock()

	flushErr := c.provider.provider.ForceFlush(ctx)
	if last {
		return errors.Join(flushErr, c.provider.provider.Shutdown(ctx))
	}
	return flushErr
}

func (m *Manager) Context(id string) (*Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.contexts[id]
	return c, ok
}

func (m *Manager) ContextIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := make([]string, 0, len(m.contexts))
	for id := range m.contexts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (m *Manager) CloseAll(ctx context.Context) error {
	m.mu.Lock()
	contexts := make([]*Context, 0, len(m.contexts))
	for _, current := range m.contexts {
		contexts = append(contexts, current)
	}
	m.mu.Unlock()

	var errs []error
	for _, current := range contexts {
		if err := current.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *Context) applyAttributesLocked() {
	if c.span == nil || c.stopped {
		return
	}
	c.span.SetAttributes(toOTelAttributes(c.attributes)...)
}

func parseAttributes(text string) (map[string]string, error) {
	attrs := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, " ")
		if !ok || key == "" || strings.ContainsAny(key, "\t\r") {
			return nil, fmt.Errorf("%w: attribute line %q", ErrInvalidInput, line)
		}
		attrs[key] = value
	}
	return attrs, nil
}

func formatAttributes(attrs map[string]string) string {
	keys := make([]string, 0, len(attrs))
	for key := range attrs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "%s %s\n", key, attrs[key])
	}
	return b.String()
}

func cloneMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

func toOTelAttributes(attrs map[string]string) []attribute.KeyValue {
	result := make([]attribute.KeyValue, 0, len(attrs))
	keys := make([]string, 0, len(attrs))
	for key := range attrs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := attrs[key]
		result = append(result, attribute.String(key, value))
	}
	return result
}

func extractTraceparent(value string) (context.Context, error) {
	parent := propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier{
		"traceparent": value,
	})
	if !trace.SpanContextFromContext(parent).IsValid() {
		return nil, fmt.Errorf("%w: invalid traceparent", ErrInvalidInput)
	}
	return parent, nil
}
