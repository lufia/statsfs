#!/usr/bin/env bash
set -euo pipefail

fuse_setup() {
    FUSE_DIR=$(mktemp -d)
    FUSE_PID=
    trap fuse_cleanup EXIT
    mkdir "$FUSE_DIR/mnt"
    : >"$FUSE_DIR/stdout"
    : >"$FUSE_DIR/stderr"
    go build -o "$FUSE_DIR/statsfs" .
}

fuse_start() {
    local traces=$1
    local logs=$2
    local metrics=$3
    OTEL_TRACES_EXPORTER=$traces OTEL_LOGS_EXPORTER=$logs OTEL_METRICS_EXPORTER=$metrics \
        "$FUSE_DIR/statsfs" -m "$FUSE_DIR/mnt" >"$FUSE_DIR/stdout" 2>"$FUSE_DIR/stderr" &
    FUSE_PID=$!
    wait_until mountpoint -q "$FUSE_DIR/mnt"
}

fuse_cleanup() {
    local status=$?
    if mountpoint -q "$FUSE_DIR/mnt"; then
        fusermount3 -u "$FUSE_DIR/mnt" || status=1
    fi
    if [[ -n $FUSE_PID ]]; then
        if kill -0 "$FUSE_PID" 2>/dev/null; then
            kill "$FUSE_PID" 2>/dev/null || true
        fi
        wait "$FUSE_PID" 2>/dev/null || true
    fi
    if (( status != 0 )); then
        echo '--- statsfs stderr ---' >&2
        cat "$FUSE_DIR/stderr" >&2
        echo '--- statsfs stdout ---' >&2
        cat "$FUSE_DIR/stdout" >&2
    fi
    rm -rf -- "$FUSE_DIR"
    exit "$status"
}

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

wait_until() {
    for _ in {1..100}; do
        if "$@"; then return 0; fi
        if ! kill -0 "$FUSE_PID" 2>/dev/null; then
            fail 'statsfs exited unexpectedly'
        fi
        sleep 0.1
    done
    fail "timed out waiting for $*"
}
