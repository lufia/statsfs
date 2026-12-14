#!/usr/bin/env bash
set -euo pipefail

dir=$(mktemp -d)
pid=
cleanup() {
    local status=$?
    if mountpoint -q "$dir/mnt"; then
        fusermount3 -u "$dir/mnt" || status=1
    fi
    if [[ -n $pid ]]; then
        if kill -0 "$pid" 2>/dev/null; then
            kill "$pid" 2>/dev/null || true
        fi
        wait "$pid" 2>/dev/null || true
    fi
    if (( status != 0 )); then
        printf '%s\n' '--- otelfs stderr ---' >&2
        cat "$dir/stderr" >&2
        printf '%s\n' '--- otelfs stdout ---' >&2
        cat "$dir/stdout" >&2
    fi
    rm -rf -- "$dir"
    exit "$status"
}
trap cleanup EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

wait_until() {
    for _ in {1..100}; do
        if "$@"; then return 0; fi
        if ! kill -0 "$pid" 2>/dev/null; then
            fail 'otelfs exited unexpectedly'
        fi
        sleep 0.1
    done
    fail "timed out waiting for $*"
}

mkdir "$dir/mnt"
go build -o "$dir/otelfs" ./cmd/otelfs
OTEL_TRACES_EXPORTER=console "$dir/otelfs" -m "$dir/mnt" >"$dir/stdout" 2>"$dir/stderr" &
pid=$!
wait_until mountpoint -q "$dir/mnt"
mnt=$dir/mnt

printf '%s\n' 'service.name worker-a' >"$mnt/attr"
exec {ctxfd}<"$mnt/clone"
read -r ctx <&"$ctxfd" || fail 'cannot read root context ID'
[[ -d "$mnt/$ctx" ]] || fail 'missing root context'
printf '%s\n' 'zeta parent' 'alpha shared' >"$mnt/$ctx/attr"

if printf '%s\n' 'traceparent invalid' >"$mnt/$ctx/tracectl" 2>/dev/null; then
    fail 'invalid traceparent was accepted'
fi

exec {spanfd}<"$mnt/$ctx/trace"
read -r span <&"$spanfd" || fail 'cannot read span context ID'
[[ -d "$mnt/$span" ]] || fail 'missing span context'
printf '%s\n' 'name integration test' >"$mnt/$span/tracectl"
grep -Fxq 'name integration test' "$mnt/$span/tracectl" || fail 'span name was not retained'
grep -Eq '^traceparent 00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$' "$mnt/$span/tracectl" ||
    fail 'span traceparent was not exposed'
printf '%s\n' 'zeta changed' >"$mnt/$ctx/attr"
[[ $(cat "$mnt/$span/attr") == $'alpha shared\nzeta parent' ]] ||
    fail 'child attributes were not copied at creation'

exec {dupfd}<&"$ctxfd"
exec {ctxfd}<&-
[[ -d "$mnt/$ctx" ]] || fail 'root context disappeared before last close'
exec {dupfd}<&-
[[ -d "$mnt/$span" ]] || fail 'span disappeared when its parent closed'

exec {spanfd}<&-
wait_until grep -q '"Name":"integration test"' "$dir/stdout"

python3 - "$dir/stdout" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as file:
    output = file.read()
span = json.loads(output)
assert span["Name"] == "integration test", span
attributes = {item["Key"]: item["Value"]["Value"] for item in span["Attributes"]}
assert attributes["alpha"] == "shared", attributes
assert attributes["zeta"] == "parent", attributes
resource = {item["Key"]: item["Value"]["Value"] for item in span["Resource"]}
assert resource["service.name"] == "worker-a", resource
PY

printf '%s\n' 'FUSE integration test passed'
