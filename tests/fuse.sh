#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."

for signal in trace logs metrics; do
    bash "tests/fuse_${signal}.sh"
done

echo 'FUSE integration tests passed'
