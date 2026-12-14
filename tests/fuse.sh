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
[[ $(ls -1 "$mnt" | wc -l) -eq 3 ]] || fail 'clone did not create a context at open'
read -r ctx <&"$ctxfd" || fail 'cannot read root context ID'
[[ -d "$mnt/$ctx" ]] || fail 'missing root context'
grep -Fxq 'state pending' "$mnt/$ctx/tracectl" || fail 'root is not pending'
if printf '%s\n' 'traceparent invalid' >"$mnt/$ctx/tracectl" 2>/dev/null; then fail 'invalid traceparent was accepted'; fi
incoming=00-0123456789abcdef0123456789abcdef-0123456789abcdef-01
printf 'traceparent %s\n' "$incoming" >"$mnt/$ctx/tracectl"
grep -Fxq "traceparent $incoming" "$mnt/$ctx/tracectl" || fail 'parent was not retained'
if read -r extra <&"$ctxfd"; then fail 'clone did not return EOF'; fi
printf '%s\n' 'zeta parent' 'alpha shared' >"$mnt/$ctx/attr"
printf '%s\n' 'name parent span' >"$mnt/$ctx/tracectl"
printf '%s\n' 'start' >"$mnt/$ctx/tracectl"
grep -Fxq 'state running' "$mnt/$ctx/tracectl" || fail 'root span did not start'
if printf '%s\n' 'start' >"$mnt/$ctx/tracectl" 2>/dev/null; then fail 'duplicate start accepted'; fi

exec {spanfd}<"$mnt/$ctx/clone"
read -r span <&"$spanfd" || fail 'cannot read span context ID'
[[ -d "$mnt/$span" ]] || fail 'missing span context'
grep -Fxq 'state pending' "$mnt/$span/tracectl" || fail 'clone unexpectedly started span'
if printf '%s\n' 'stop' >"$mnt/$span/tracectl" 2>/dev/null; then fail 'stop before start accepted'; fi
printf '%s\n' 'name integration test' >"$mnt/$span/tracectl"
printf '%s\n' 'child.value before-start' >"$mnt/$span/attr"
printf '%s\n' 'start' >"$mnt/$span/tracectl"
grep -Fxq 'name integration test' "$mnt/$span/tracectl" || fail 'span name was not retained'
grep -Eq '^traceparent 00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$' "$mnt/$span/tracectl" ||
    fail 'span traceparent was not exposed'
printf '%s\n' 'zeta changed' >"$mnt/$ctx/attr"
printf '%s\n' 'service.name worker-b' >"$mnt/attr"
[[ $(cat "$mnt/$span/attr") == $'alpha shared\nchild.value before-start\nzeta parent' ]] ||
    fail 'child attributes were not copied at creation'

printf '%s\n' 'stop' >"$mnt/$ctx/tracectl"
grep -Fxq 'state stopped' "$mnt/$ctx/tracectl" || fail 'parent did not stop'
if printf '%s\n' 'stop' >"$mnt/$ctx/tracectl" 2>/dev/null; then fail 'duplicate stop accepted'; fi
exec {dupfd}<&"$ctxfd"
exec {ctxfd}<&-
[[ -d "$mnt/$ctx" ]] || fail 'root context disappeared before last close'
exec {dupfd}<&-
[[ -d "$mnt/$span" ]] || fail 'span disappeared when its parent closed'

exec {spanfd}<&-
wait_until grep -q '"Name":"integration test"' "$dir/stdout"

go run tests/check.go "$dir/stdout" "$mnt/clone"

printf '%s\n' 'FUSE integration test passed'
