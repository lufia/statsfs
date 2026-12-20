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
        echo '--- statsfs stderr ---' >&2
        cat "$dir/stderr" >&2
        echo '--- statsfs stdout ---' >&2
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
            fail 'statsfs exited unexpectedly'
        fi
        sleep 0.1
    done
    fail "timed out waiting for $*"
}

mkdir "$dir/mnt"
go build -o "$dir/statsfs" .
OTEL_TRACES_EXPORTER=console OTEL_LOGS_EXPORTER=none OTEL_METRICS_EXPORTER=none "$dir/statsfs" -m "$dir/mnt" >"$dir/stdout" 2>"$dir/stderr" &
pid=$!
wait_until mountpoint -q "$dir/mnt"
mnt=$dir/mnt

echo 'service.name worker-a' >"$mnt/attr"
exec {ctxfd}<>"$mnt/clone"
[[ $(ls -1 "$mnt" | wc -l) -eq 3 ]] || fail 'clone did not create a context at open'
echo 'metric sample.dice:int gauge' >&"$ctxfd"
echo 'metric Requests counter' >&"$ctxfd"
read -r ctx <&"$ctxfd" || fail 'cannot read root context ID'
[[ -d "$mnt/$ctx" ]] || fail 'missing root context'
[[ $(cat "$mnt/$ctx/metric") == $'Requests:float counter\nsample.dice:int gauge' ]] ||
    fail 'unexpected metric definitions'
[[ -z $(cat "$mnt/$ctx/trace") ]] || fail 'unexpected initial trace settings'
[[ -f "$mnt/$ctx/log" && -f "$mnt/$ctx/errorlog" ]] || fail 'missing log files'
if cat "$mnt/$ctx/log" >/dev/null 2>&1; then fail 'log file was readable'; fi
if echo 'traceparent invalid' >"$mnt/$ctx/trace" 2>/dev/null; then fail 'invalid traceparent was accepted'; fi
incoming=00-0123456789abcdef0123456789abcdef-0123456789abcdef-01
echo "traceparent $incoming" >"$mnt/$ctx/trace"
grep -Fxq "traceparent $incoming" "$mnt/$ctx/trace" || fail 'parent was not retained'
if read -r extra <&"$ctxfd"; then fail 'clone did not return EOF'; fi
{
    echo 'zeta parent'
    echo 'alpha shared'
} >"$mnt/$ctx/attr"
echo 'start parent span' >"$mnt/$ctx/trace"
grep -Fxq 'name parent span' "$mnt/$ctx/trace" || fail 'root span name was not retained'
echo 'integration info' >"$mnt/$ctx/log"
echo 'integration error' >"$mnt/$ctx/errorlog"
echo 'sample.dice 3' >"$mnt/$ctx/metric"
if echo 'start' >"$mnt/$ctx/trace" 2>/dev/null; then fail 'duplicate start accepted'; fi

exec {spanfd}<"$mnt/$ctx/clone"
read -r span <&"$spanfd" || fail 'cannot read span context ID'
[[ -d "$mnt/$span" ]] || fail 'missing span context'
[[ $(cat "$mnt/$span/metric") == $'Requests:float counter\nsample.dice:int gauge' ]] ||
    fail 'child does not share metric definitions'
echo 'sample.dice 4' >"$mnt/$span/metric"
if echo 'stop' >"$mnt/$span/trace" 2>/dev/null; then fail 'stop before start accepted'; fi
echo 'child.value before-start' >"$mnt/$span/attr"
echo 'start integration test' >"$mnt/$span/trace"
grep -Fxq 'name integration test' "$mnt/$span/trace" || fail 'span name was not retained'
grep -Eq '^traceparent 00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$' "$mnt/$span/trace" ||
    fail 'span traceparent was not exposed'
echo 'zeta changed' >"$mnt/$ctx/attr"
echo 'service.name worker-b' >"$mnt/attr"
[[ $(cat "$mnt/$span/attr") == $'alpha shared\nchild.value before-start\nzeta parent' ]] ||
    fail 'child attributes were not copied at creation'

echo 'stop' >"$mnt/$ctx/trace"
if echo 'stop' >"$mnt/$ctx/trace" 2>/dev/null; then fail 'duplicate stop accepted'; fi
exec {dupfd}<&"$ctxfd"
exec {ctxfd}<&-
[[ -d "$mnt/$ctx" ]] || fail 'root context disappeared before last close'
exec {dupfd}<&-
[[ -d "$mnt/$span" ]] || fail 'span disappeared when its parent closed'

exec {spanfd}<&-
wait_until grep -q '"Name":"integration test"' "$dir/stdout"

go run tests/check.go "$dir/stdout" "$mnt/clone"

echo 'FUSE integration test passed'
