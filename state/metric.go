package state

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type metricInstrument struct {
	name, kind, numberType string
	record                 func(context.Context, string, []attribute.KeyValue) error
}

func (c *Context) Metrics() string {
	c.provider.metricsMu.RLock()
	defer c.provider.metricsMu.RUnlock()
	lines := make([]string, 0, len(c.provider.metrics))
	for _, instrument := range c.provider.metrics {
		lines = append(lines, instrument.name+":"+instrument.numberType+" "+instrument.kind)
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

func (c *Context) RegisterMetric(command string) error {
	command = strings.TrimSuffix(command, "\n")
	if strings.ContainsAny(command, "\r\n") {
		return fmt.Errorf("%w: expected one metric command", ErrInvalidInput)
	}
	fields := strings.Fields(command)
	if len(fields) != 3 || fields[0] != "metric" {
		return fmt.Errorf("%w: expected metric <name>[:<type>] <kind>", ErrInvalidInput)
	}
	name, numberType, hasType := strings.Cut(fields[1], ":")
	if !hasType {
		numberType = "float"
	}
	if !validMetricName(name) || (numberType != "int" && numberType != "float") ||
		(fields[2] != "counter" && fields[2] != "gauge" && fields[2] != "histogram") {
		return fmt.Errorf("%w: invalid metric definition", ErrInvalidInput)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if !c.root {
		return fmt.Errorf("%w: metrics can only be registered on the root context", ErrInvalidInput)
	}
	p := c.provider
	p.metricsMu.Lock()
	defer p.metricsMu.Unlock()
	key := strings.ToLower(name)
	if existing, ok := p.metrics[key]; ok {
		if existing.kind == fields[2] && existing.numberType == numberType {
			return nil
		}
		return fmt.Errorf("%w: metric %q already has a different definition", ErrInvalidInput, name)
	}
	instrument, err := newMetricInstrument(p.meter, name, numberType, fields[2])
	if err != nil {
		return fmt.Errorf("%w: create metric %q: %v", ErrInvalidInput, name, err)
	}
	p.metrics[key] = instrument
	return nil
}

func (c *Context) WriteMetric(text string) error {
	text = strings.TrimSuffix(text, "\n")
	if strings.ContainsAny(text, "\r\n") {
		return fmt.Errorf("%w: expected one metric measurement", ErrInvalidInput)
	}
	fields := strings.Fields(text)
	if len(fields) != 2 {
		return fmt.Errorf("%w: expected <name> <value>", ErrInvalidInput)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	c.provider.metricsMu.RLock()
	instrument, ok := c.provider.metrics[strings.ToLower(fields[0])]
	c.provider.metricsMu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: metric %q is not registered", ErrInvalidInput, fields[0])
	}
	ctx := c.parent
	if c.span != nil {
		ctx = trace.ContextWithSpan(ctx, c.span)
	}
	return instrument.record(ctx, fields[1], toOTelAttributes(c.attributes))
}

func validMetricName(name string) bool {
	if len(name) == 0 || len(name) > 255 {
		return false
	}
	for i, r := range name {
		alpha := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		if !alpha && (i == 0 || !(r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-' || r == '/')) {
			return false
		}
	}
	return true
}

func newMetricInstrument(meter metric.Meter, name, numberType, kind string) (metricInstrument, error) {
	result := metricInstrument{name: name, kind: kind, numberType: numberType}
	if numberType == "int" {
		var record func(context.Context, int64, metric.MeasurementOption)
		switch kind {
		case "counter":
			instrument, err := meter.Int64Counter(name)
			if err != nil {
				return result, err
			}
			record = func(ctx context.Context, value int64, opt metric.MeasurementOption) { instrument.Add(ctx, value, opt) }
		case "gauge":
			instrument, err := meter.Int64Gauge(name)
			if err != nil {
				return result, err
			}
			record = func(ctx context.Context, value int64, opt metric.MeasurementOption) {
				instrument.Record(ctx, value, opt)
			}
		case "histogram":
			instrument, err := meter.Int64Histogram(name)
			if err != nil {
				return result, err
			}
			record = func(ctx context.Context, value int64, opt metric.MeasurementOption) {
				instrument.Record(ctx, value, opt)
			}
		}
		result.record = func(ctx context.Context, input string, attrs []attribute.KeyValue) error {
			value, err := strconv.ParseInt(input, 10, 64)
			if err != nil || ((kind == "counter" || kind == "histogram") && value < 0) {
				return fmt.Errorf("%w: invalid metric value %q", ErrInvalidInput, input)
			}
			record(ctx, value, metric.WithAttributes(attrs...))
			return nil
		}
	} else {
		var record func(context.Context, float64, metric.MeasurementOption)
		switch kind {
		case "counter":
			instrument, err := meter.Float64Counter(name)
			if err != nil {
				return result, err
			}
			record = func(ctx context.Context, value float64, opt metric.MeasurementOption) {
				instrument.Add(ctx, value, opt)
			}
		case "gauge":
			instrument, err := meter.Float64Gauge(name)
			if err != nil {
				return result, err
			}
			record = func(ctx context.Context, value float64, opt metric.MeasurementOption) {
				instrument.Record(ctx, value, opt)
			}
		case "histogram":
			instrument, err := meter.Float64Histogram(name)
			if err != nil {
				return result, err
			}
			record = func(ctx context.Context, value float64, opt metric.MeasurementOption) {
				instrument.Record(ctx, value, opt)
			}
		}
		result.record = func(ctx context.Context, input string, attrs []attribute.KeyValue) error {
			value, err := strconv.ParseFloat(input, 64)
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) ||
				((kind == "counter" || kind == "histogram") && value < 0) {
				return fmt.Errorf("%w: invalid metric value %q", ErrInvalidInput, input)
			}
			record(ctx, value, metric.WithAttributes(attrs...))
			return nil
		}
	}
	return result, nil
}
