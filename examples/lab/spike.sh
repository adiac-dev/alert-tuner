#!/usr/bin/env bash
# Create noise: a short CPU spike that is NOT an incident (not logged).
#
#   ./spike.sh [seconds]     # default 60
set -euo pipefail

secs=${1:-60}
cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu)

pids=()
cleanup() { kill "${pids[@]}" 2>/dev/null || true; }
trap cleanup EXIT
trap 'exit 130' INT TERM

for _ in $(seq "$cores"); do yes > /dev/null & pids+=($!); done
echo "spike: $cores cores busy for ${secs}s (noise, not logged)"
sleep "$secs" & pids+=($!); wait $!   # interruptible: Ctrl-C stops at once
echo "spike done"
