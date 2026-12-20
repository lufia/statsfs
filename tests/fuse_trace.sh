#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
source tests/fuse_common.sh
fuse_setup
fuse_start console none none
mnt=$FUSE_DIR/mnt

echo 'service.name worker-a' >"$mnt/attr"
exec {ctxfd}<>"$mnt/clone"
[[ $(ls -1 "$mnt" | wc -l) -eq 3 ]] || fail 'clone did not create a context at open'
read -r ctx <&"$ctxfd" || fail 'cannot read root context ID'
[[ -d "$mnt/$ctx" ]] || fail 'missing root context'
[[ -z $(cat "$mnt/$ctx/trace") ]] || fail 'unexpected initial trace settings'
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
if echo 'start' >"$mnt/$ctx/trace" 2>/dev/null; then fail 'duplicate start accepted'; fi

exec {spanfd}<"$mnt/$ctx/clone"
read -r span <&"$spanfd" || fail 'cannot read span context ID'
[[ -d "$mnt/$span" ]] || fail 'missing span context'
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
wait_until grep -q '"Name":"integration test"' "$FUSE_DIR/stdout"
go run ./tests trace "$FUSE_DIR/stdout" "$mnt/clone"

echo 'FUSE trace integration test passed'
