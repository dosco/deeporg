#!/usr/bin/env bash
# The service and queue suites share this disposable three-primary cluster.
set -euo pipefail
cd "$(dirname "$0")/.."
scratch=$(mktemp -d)
pids=()
seeds=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  wait || true
  rm -rf "$scratch"
}
trap cleanup EXIT
base=$((16000 + RANDOM % 7000))
for port in "$base" "$((base+1))" "$((base+2))"; do
  dir="$scratch/$port"
  mkdir "$dir"
  redis-server --port "$port" --bind 127.0.0.1 --dir "$dir" --save "" \
    --cluster-enabled yes --cluster-node-timeout 2000 --appendonly no \
    > "$dir/server.log" 2>&1 &
  pid=$!
  pids+=("$pid")
  for _ in {1..100}; do
    if grep -qi "ready to accept connections" "$dir/server.log"; then break; fi
    if ! kill -0 "$pid" 2>/dev/null; then break; fi
    sleep 0.05
  done
  if ! grep -qi "ready to accept connections" "$dir/server.log" || ! kill -0 "$pid" 2>/dev/null; then
    cat "$dir/server.log" >&2
    exit 1
  fi
  seeds+=("127.0.0.1:$port")
done
redis-cli --cluster create "${seeds[@]}" --cluster-yes --cluster-replicas 0
for seed in "${seeds[@]}"; do
  for _ in {1..100}; do
    if redis-cli -p "${seed##*:}" cluster info | grep -q 'cluster_state:ok'; then break; fi
    sleep 0.1
  done
  redis-cli -p "${seed##*:}" cluster info | grep -q 'cluster_state:ok'
done
export DEEPORG_TEST_QUEUE_CLUSTER="redis://${seeds[0]}"
go test -race -count=1 -run '^(TestQueue.*|TestRecurring.*|TestRedisClusterCoordinatesServiceReplicas)$' ./serv/internal/taskqueue ./serv
