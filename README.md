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