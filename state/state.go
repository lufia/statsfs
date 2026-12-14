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
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

var (
	ErrInvalidInput = errors.New("invalid input")
	ErrClosed       = errors.New("context is closed")
)

type Provider interface {
	Tracer(name string, options ...trace.TracerOption) trace.Tracer
	ForceFlush(context.Context) error
	Shutdown(context.Context) error
}

type ProviderFactory func(resourceAttributes map[string]string) (Provider, error)

// TraceConfig contains per-open settings used when a context is created.
type TraceConfig struct {
	name   string
	parent context.Context
}

func (c *TraceConfig) Write(text string) error {
	if text == "" {
		return nil
	}
	next := *c
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok || value == "" {
			return fmt.Errorf("%w: trace control command %q", ErrInvalidInput, line)
		}
		switch key {
		case "name":
			next.name = value
		case "traceparent":
			parent, err := extractTraceparent(value)
			if err != nil {
				return err
			}
			next.parent = parent
		default:
			return fmt.Errorf("%w: unknown trace control command %q", ErrInvalidInput, key)
		}
	}
	*c = next
	return nil
}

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
	closed             bool
}

type providerState struct {
	provider Provider
	refs     int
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
	return m.NewRootWithConfig(TraceConfig{})
}

func (m *Manager) NewRootWithConfig(config TraceConfig) (*Context, error) {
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
	m.nextID++
	id := fmt.Sprintf("ctx-%d", m.nextID)
	ps := &providerState{provider: provider, refs: 1}
	root := &Context{
		manager:            m,
		id:                 id,
		provider:           ps,
		resourceAttributes: resourceAttributes,
		attributes:         make(map[string]string),
		parent:             context.Background(),
	}
	if config.parent != nil {
		root.parent = config.parent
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

func (c *Context) StartChild() (*Context, error) {
	return c.StartChildWithConfig(TraceConfig{})
}

func (c *Context) StartChildWithConfig(config TraceConfig) (*Context, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ErrClosed
	}

	parent := c.parent
	if c.span != nil {
		parent = trace.ContextWithSpan(parent, c.span)
	}
	if config.parent != nil {
		parent = config.parent
	}
	attrs := cloneMap(c.attributes)
	childCtx, span := c.provider.provider.Tracer("otelfs").Start(
		parent,
		config.name,
		trace.WithAttributes(toOTelAttributes(attrs)...),
	)

	m := c.manager
	m.mu.Lock()
	m.nextID++
	id := fmt.Sprintf("ctx-%d", m.nextID)
	c.provider.refs++
	child := &Context{
		manager:            m,
		id:                 id,
		provider:           c.provider,
		resourceAttributes: cloneMap(c.resourceAttributes),
		attributes:         attrs,
		parent:             childCtx,
		span:               span,
		spanName:           config.name,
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
	if c.span == nil {
		return nil
	}
	c.spanName = name
	c.span.SetName(name)
	return nil
}

func (c *Context) TraceControl() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	var lines []string
	if c.span != nil {
		if c.spanName != "" {
			lines = append(lines, "name "+c.spanName)
		}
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
	var spanName string
	var parent context.Context
	setName := false
	setParent := false
	for _, line := range lines {
		key, value, ok := strings.Cut(line, " ")
		if !ok || value == "" {
			return fmt.Errorf("%w: trace control command %q", ErrInvalidInput, line)
		}
		switch key {
		case "name":
			spanName = value
			setName = true
		case "traceparent":
			var err error
			parent, err = extractTraceparent(value)
			if err != nil {
				return err
			}
			setParent = true
		default:
			return fmt.Errorf("%w: unknown trace control command %q", ErrInvalidInput, key)
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if setParent && c.span != nil {
		return fmt.Errorf("%w: cannot change traceparent after span start", ErrInvalidInput)
	}
	if setName && c.span != nil {
		c.spanName = spanName
		c.span.SetName(spanName)
	}
	if setParent {
		c.parent = parent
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
	if c.span != nil {
		c.span.End()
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
	if c.span == nil {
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
