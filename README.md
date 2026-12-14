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

Open `clone` and `trace` read-write. Write trace settings to that open file
before the first read; the read creates the context and returns its ID.
Closing without reading creates nothing. After the first read, further
writes fail and reads return the rest of the ID followed by EOF.

```bash
exec {ctxfd}<>mtpt/clone
printf 'traceparent %s\n' "$incoming" >&"$ctxfd"
read -r ctx <&"$ctxfd"

exec {spanfd}<>"mtpt/$ctx/trace"
printf '%s\n' 'name fetch data' >&"$spanfd"
read -r span <&"$spanfd"
cat "mtpt/$span/tracectl"

exec {spanfd}<&-
exec {ctxfd}<&-
```

`tracectl` is read-only. `name` sets the new span's initial name; on a
spanless `clone` it is ignored. A `traceparent` supplied to `trace` overrides
the parent context for that span. Resource and inherited attributes are
snapshotted when the context is created by the first read.