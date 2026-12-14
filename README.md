# statsfs

`otelfs` exposes tracing operations through a mounted FUSE filesystem. The
portable state and OpenTelemetry lifecycle live in `state`; the Linux-facing
filesystem adapter is in `internal/fusefs`. A future Plan 9 9P adapter can use
the same state package without depending on FUSE.

## Build and run

The current FUSE implementation uses go-fuse v3. Its current release is a
release candidate, so the dependency is pinned to `v3.0.0-rc1`.

```sh
go build -o otelfs ./cmd/otelfs
mkdir -p mtpt
OTEL_TRACES_EXPORTER=console ./otelfs -m mtpt
```

The console exporter writes SDK-formatted spans to standard output. Each root
context gets a tracer provider with a snapshot of the resource attributes from
`mtpt/attr`; child contexts share that provider and copy their parent's
attributes at creation. Attribute writes upsert keys; removing keys is not
supported. Closing a context flushes completed spans, and the provider is shut
down after its last context closes.

The `state` package does not import go-fuse. The FUSE adapter is Linux-oriented;
Plan 9 requires a separate 9P adapter and cannot mount this FUSE implementation.

## Creating spans

Opening `clone` creates a context and reading it returns the context ID.
Opening a context's `clone` creates a child with snapshots of its attributes,
resource and current trace context; it does not start a span.

```bash
exec {ctxfd}<mtpt/clone
read -r ctx <&"$ctxfd"
printf 'traceparent %s\n' "$incoming" >"mtpt/$ctx/tracectl"
printf '%s\n' 'component worker' >"mtpt/$ctx/attr"
printf '%s\n' 'name fetch data' >"mtpt/$ctx/tracectl"
printf '%s\n' 'start' >"mtpt/$ctx/tracectl"

exec {childfd}<"mtpt/$ctx/clone"
read -r child <&"$childfd"
printf '%s\n' 'name parse data' >"mtpt/$child/tracectl"
printf '%s\n' 'start' >"mtpt/$child/tracectl"
printf '%s\n' 'stop' >"mtpt/$child/tracectl"
exec {childfd}<&-
printf '%s\n' 'stop' >"mtpt/$ctx/tracectl"
exec {ctxfd}<&-
```

`tracectl` accepts one command per write. Set `name` and `traceparent` before
`start`; attributes already in `attr` are included at span start. `name` and
attributes may also be updated while the span is running. `tracectl` reports
`state pending`, `state running` or `state stopped` and the current trace
context when present. A span can be started and stopped once; closing a context
automatically stops a running span, but does not start a pending one.