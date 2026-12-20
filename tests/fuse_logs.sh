#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
source tests/fuse_common.sh
fuse_setup
fuse_start none console none
mnt=$FUSE_DIR/mnt

echo 'service.name worker-a' >"$mnt/attr"
exec {ctxfd}<"$mnt/clone"
read -r ctx <&"$ctxfd" || fail 'cannot read root context ID'
[[ -f "$mnt/$ctx/log" && -f "$mnt/$ctx/errorlog" ]] || fail 'missing log files'
if cat "$mnt/$ctx/log" >/dev/null 2>&1; then fail 'log file was readable'; fi
{
    echo 'zeta parent'
    echo 'alpha shared'
} >"$mnt/$ctx/attr"
incoming=00-0123456789abcdef0123456789abcdef-0123456789abcdef-01
echo "traceparent $incoming" >"$mnt/$ctx/trace"
echo 'start parent span' >"$mnt/$ctx/trace"
echo 'integration info' >"$mnt/$ctx/log"
echo 'integration error' >"$mnt/$ctx/errorlog"

exec {spanfd}<"$mnt/$ctx/clone"
read -r span <&"$spanfd" || fail 'cannot read child context ID'
echo 'child.value before-start' >"$mnt/$span/attr"
echo 'start integration test' >"$mnt/$span/trace"
echo 'child integration info' >"$mnt/$span/log"
echo 'stop' >"$mnt/$span/trace"
echo 'stop' >"$mnt/$ctx/trace"
exec {spanfd}<&-
exec {ctxfd}<&-

wait_until grep -q 'child integration info' "$FUSE_DIR/stdout"
go run ./tests logs "$FUSE_DIR/stdout"

echo 'FUSE logs integration test passed'
