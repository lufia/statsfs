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
exec {discardfd}<>"$mnt/clone"
printf '%s\n' 'name discarded' >&"$discardfd"
[[ $(ls -1 "$mnt" | wc -l) -eq 2 ]] || fail 'clone created a context before read'
exec {discardfd}<&-
[[ $(ls -1 "$mnt" | wc -l) -eq 2 ]] || fail 'closing unread clone created a context'

exec {ctxfd}<>"$mnt/clone"
if printf '%s\n' 'traceparent invalid' >&"$ctxfd" 2>/dev/null; then
    fail 'invalid traceparent was accepted'
fi
incoming=00-0123456789abcdef0123456789abcdef-0123456789abcdef-01
printf 'traceparent %s\n' "$incoming" >&"$ctxfd"
read -r ctx <&"$ctxfd" || fail 'cannot read root context ID'
[[ -d "$mnt/$ctx" ]] || fail 'missing root context'
grep -Fxq "traceparent $incoming" "$mnt/$ctx/tracectl" || fail 'parent was not retained'
if read -r extra <&"$ctxfd"; then fail 'clone did not return EOF'; fi
if printf '%s\n' 'name too late' >&"$ctxfd" 2>/dev/null; then
    fail 'clone accepted a write after read'
fi
printf '%s\n' 'zeta parent' 'alpha shared' >"$mnt/$ctx/attr"

if printf '%s\n' 'name invalid' >"$mnt/$ctx/tracectl" 2>/dev/null; then
    fail 'tracectl accepted a write'
fi

exec {discardfd}<>"$mnt/$ctx/trace"
printf '%s\n' 'name discarded' >&"$discardfd"
[[ $(ls -1 "$mnt" | wc -l) -eq 3 ]] || fail 'trace created a context before read'
exec {discardfd}<&-

exec {spanfd}<>"$mnt/$ctx/trace"
printf '%s\n' 'name integration test' >&"$spanfd"
span_parent=00-fedcba9876543210fedcba9876543210-fedcba9876543210-01
printf 'traceparent %s\n' "$span_parent" >&"$spanfd"
read -r span <&"$spanfd" || fail 'cannot read span context ID'
[[ -d "$mnt/$span" ]] || fail 'missing span context'
if read -r extra <&"$spanfd"; then fail 'trace did not return EOF'; fi
if printf '%s\n' 'name too late' >&"$spanfd" 2>/dev/null; then
    fail 'trace accepted a write after read'
fi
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
assert span["Parent"]["TraceID"] == "fedcba9876543210fedcba9876543210", span
assert span["Parent"]["SpanID"] == "fedcba9876543210", span
attributes = {key: value for item in span["Attributes"] for key, value in item.items()}
assert attributes["alpha"] == "shared", attributes
assert attributes["zeta"] == "parent", attributes
resource = span["Resource"]
assert resource["service.name"] == "worker-a", resource
print("Validated trace:")
print(json.dumps(span, indent=2))
PY

python3 - "$mnt/clone" <<'PY'
import os
import sys

fd = os.open(sys.argv[1], os.O_RDWR)
try:
    os.write(fd, b"name ignored\n")
    data = b""
    while True:
        part = os.read(fd, 1)
        if not part:
            break
        data += part
    assert data.startswith(b"ctx-") and data.endswith(b"\n"), data
    assert os.read(fd, 1) == b""
finally:
    os.close(fd)
PY

printf '%s\n' 'FUSE integration test passed'
