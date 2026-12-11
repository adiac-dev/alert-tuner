#!/usr/bin/env bash
# Create a real, known incident: sustained CPU load, logged to incidents.csv.
#
#   ./incident.sh <minutes> [name] [percent-of-cores]
#
#   ./incident.sh 20 "batch job"            # all cores at 100% for 20 minutes
#   ./incident.sh 30 "noisy neighbour" 50   # half the cores: a partial, harder-to-catch incident
set -euo pipefail

mins=${1:?usage: ./incident.sh <minutes> [name] [percent-of-cores]}
name=${2:-cpu incident}
pct=${3:-100}

cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu)
workers=$(( cores * pct / 100 )); (( workers < 1 )) && workers=1
secs=$(awk -v m="$mins" 'BEGIN { printf "%d", m * 60 }')

pids=()
cleanup() { kill "${pids[@]}" 2>/dev/null || true; }
trap cleanup EXIT                       # never leave the CPU pinned...
trap 'exit 130' INT TERM                # ...even on Ctrl-C

start=$(date -u +%Y-%m-%dT%H:%M:%SZ)
for _ in $(seq "$workers"); do yes > /dev/null & pids+=($!); done
echo "incident '$name': $workers/$cores cores busy for ${mins}m (Ctrl-C aborts and logs nothing)"
sleep "$secs" & pids+=($!); wait $!   # interruptible: Ctrl-C stops at once
cleanup
end=$(date -u +%Y-%m-%dT%H:%M:%SZ)

csv=${INCIDENTS_CSV:-incidents.csv}
[[ -f $csv ]] || echo "start,end,name" > "$csv"
echo "$start,$end,$name" >> "$csv"
echo "recorded in $csv: $start -> $end"
