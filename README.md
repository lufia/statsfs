# statsfs

`statsfs` exposes tracing operations through a mounted FUSE filesystem. The
portable state and OpenTelemetry lifecycle live in `state`; the Linux-facing
filesystem adapter is in `internal/fusefs`. A future Plan 9 9P adapter can use
the same state package without depending on FUSE.

## Build and run

The current FUSE implementation uses go-fuse v3. Its current release is a
release candidate, so the dependency is pinned to `v3.0.0-rc1`.

```sh
go install github.com/lufia/statsfs
mkdir -p mtpt
OTEL_TRACES_EXPORTER=console OTEL_LOGS_EXPORTER=console OTEL_METRICS_EXPORTER=console statsfs -m mtpt
```

The console exporters write SDK-formatted spans, logs and metrics to standard
output. Each root context gets trace, log and metric providers with a snapshot
of the resource attributes from `mtpt/attr`; child contexts share those
providers and copy their parent's attributes at creation. Attribute writes
upsert keys; removing keys is not supported. Closing a context flushes
completed spans and logs, and the providers are shut down after the last
context closes.

The provider also reads resource attributes from `OTEL_RESOURCE_ATTRIBUTES` and
the service name from `OTEL_SERVICE_NAME`. Attributes written to `mtpt/attr`
take precedence over environment resource attributes.

The `state` package does not import go-fuse. The FUSE adapter is Linux-oriented;
Plan 9 requires a separate 9P adapter and cannot mount this FUSE implementation.

## Creating spans

Opening `clone` creates a context and reading it returns the context ID.
Opening a context's `clone` creates a child with snapshots of its attributes,
resource and current trace context; it does not start a span.

```bash
exec {ctxfd}<mtpt/clone
read -r ctx <&"$ctxfd"
echo "traceparent $incoming" >"mtpt/$ctx/trace"
echo 'component worker' >"mtpt/$ctx/attr"
echo 'start fetch data' >"mtpt/$ctx/trace"

exec {childfd}<"mtpt/$ctx/clone"
read -r child <&"$childfd"
echo 'start parse data' >"mtpt/$child/trace"
echo 'stop' >"mtpt/$child/trace"
exec {childfd}<&-
echo 'stop' >"mtpt/$ctx/trace"
exec {ctxfd}<&-
```

`trace` accepts one command per write. Use `start <name>` to set the span name
and start it in one write; `start` without a name is also allowed. Set
`traceparent` before starting; attributes already in `attr` are included at span
start. `name` and attributes may also be updated while the span is running.
Write `status` followed by an error message (for example,
`status connection failed`) before or during the span to set its status to
Error. The message must not be empty; writing a new message replaces the
previous one. Status is not inherited by child contexts.
`trace` reports the name, status message, and current trace context when present.
A span can be started and stopped once; closing a context automatically stops
a running span, but does not start a ready one.

## Writing logs

Each context directory contains write-only `log` and `errorlog` files. Every
write emits one OpenTelemetry log record whose body is exactly the written
text, including any newline. `log` uses `SeverityInfo1`; `errorlog` uses
`SeverityError1`. Records are associated with the context's current trace
context when one is available, and include its `attr` attributes at the time
of each write.

```bash
echo 'request accepted' >"mtpt/$ctx/log"
echo 'upstream unavailable' >"mtpt/$ctx/errorlog"
```

## Metrics

Open the root `clone` read-write to register metrics for that root context and
its descendants. Registration is not allowed on a child context's `clone`.

```bash
exec {fd}<>mtpt/clone
echo 'metric sample.dice:int gauge' >&"$fd"
read -r ctx <&"$fd"
echo 'sample.dice 3' >"mtpt/$ctx/metric"
exec {fd}>&-
```

Registration uses `metric <name>[:<type>] <kind>`. Types are `int` (int64) and
`float` (float64, the default); kinds are `counter`, `gauge`, and `histogram`.
Each write to a context's `metric` file records `<name> <value>` using its
current attributes and trace context. Counter increments and histogram values
must be non-negative. Reading `metric` lists the registered definitions, one
`<name>:<type> <kind>` per line.
Definitions are shared within a root context's provider; re-registering the same
definition is allowed, but changing its kind or type is an error. Configure the
exporter using `OTEL_METRICS_EXPORTER`.