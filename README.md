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
OTEL_TRACES_EXPORTER=console statsfs -m mtpt
```

The console exporter writes SDK-formatted spans to standard output. Each root
context gets a tracer provider with a snapshot of the resource attributes from
`mtpt/attr`; child contexts share that provider and copy their parent's
attributes at creation. Attribute writes upsert keys; removing keys is not
supported. Closing a context flushes completed spans, and the provider is shut
down after its last context closes.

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
echo "traceparent $incoming" >"mtpt/$ctx/tracectl"
echo 'component worker' >"mtpt/$ctx/attr"
echo 'name fetch data' >"mtpt/$ctx/tracectl"
echo 'start' >"mtpt/$ctx/tracectl"

exec {childfd}<"mtpt/$ctx/clone"
read -r child <&"$childfd"
echo 'name parse data' >"mtpt/$child/tracectl"
echo 'start' >"mtpt/$child/tracectl"
echo 'stop' >"mtpt/$child/tracectl"
exec {childfd}<&-
echo 'stop' >"mtpt/$ctx/tracectl"
exec {ctxfd}<&-
```

`tracectl` accepts one command per write. Set `name` and `traceparent` before
`start`; attributes already in `attr` are included at span start. `name` and
attributes may also be updated while the span is running. Write `status` followed
by an error message (for example, `status connection failed`) before or during
the span to set its status to Error. The message must not be empty; writing a new
message replaces the previous one. Status is not inherited by child contexts.
`tracectl` reports a read-only `state`: `ready` before start, `running` after
start, and `stopped` after stop. It also reports the name, status message, and
current trace context when present. A span can be started and stopped once;
closing a context automatically stops a running span, but does not start a
ready one.