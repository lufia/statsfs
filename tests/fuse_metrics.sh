#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
source tests/fuse_common.sh
fuse_setup
fuse_start none none console
mnt=$FUSE_DIR/mnt

echo 'service.name worker-a' >"$mnt/attr"
exec {ctxfd}<>"$mnt/clone"
echo 'metric sample.dice:int gauge' >&"$ctxfd"
echo 'metric Requests counter' >&"$ctxfd"
read -r ctx <&"$ctxfd" || fail 'cannot read root context ID'
[[ -d "$mnt/$ctx" ]] || fail 'missing root context'
[[ $(cat "$mnt/$ctx/metric") == $'Requests:float counter\nsample.dice:int gauge' ]] ||
    fail 'unexpected metric definitions'
{
    echo 'zeta parent'
    echo 'alpha shared'
} >"$mnt/$ctx/attr"
echo 'sample.dice 3' >"$mnt/$ctx/metric"
echo 'Requests 1' >"$mnt/$ctx/metric"

exec {spanfd}<"$mnt/$ctx/clone"
read -r span <&"$spanfd" || fail 'cannot read child context ID'
[[ $(cat "$mnt/$span/metric") == $'Requests:float counter\nsample.dice:int gauge' ]] ||
    fail 'child does not share metric definitions'
echo 'child.value before-start' >"$mnt/$span/attr"
echo 'sample.dice 4' >"$mnt/$span/metric"
echo 'Requests 2' >"$mnt/$span/metric"
exec {spanfd}<&-
exec {ctxfd}<&-

wait_until grep -q '"sample.dice"' "$FUSE_DIR/stdout"
go run ./tests metrics "$FUSE_DIR/stdout"

echo 'FUSE metrics integration test passed'
