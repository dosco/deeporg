#!/usr/bin/env bash
# Boot a fresh copy of the built-in demo and exercise its public HTTP routes.
set -euo pipefail
cd "$(dirname "$0")/.."
repo="$(pwd)"
for name in OPENAI_API_KEY TYPESAFE_API_KEY; do
  if [[ -z "${!name:-}" && -f .env ]]; then
    value="$(sed -n "s/^${name}=//p" .env | head -1)"
    value="${value%\"}"; value="${value#\"}"
    value="${value%\'}"; value="${value#\'}"
    export "$name=$value"
  fi
done
: "${OPENAI_API_KEY:?Set OPENAI_API_KEY for Luna}"
: "${TYPESAFE_API_KEY:?Set TYPESAFE_API_KEY for Jev}"

scratch="$(mktemp -d "${TMPDIR:-/tmp}/deeporg-mrr-eval.XXXXXX")"
server_pid=""
cleanup() {
  if [[ -n "$server_pid" ]]; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  echo "Demo log and isolated state are in $scratch"
}
trap cleanup EXIT

# Let the OS choose a loopback port so the eval never takes over a running demo.
port="$(node --input-type=module -e 'import net from "node:net"; const s = net.createServer(); s.listen(0, "127.0.0.1", () => { console.log(s.address().port); s.close(); });')"
go build -o "$scratch/deeporg" ./cmd
(
  cd "$scratch"
  export GO_ENV=agentic GJ_HOST_PORT="127.0.0.1:$port"
  export GJ_AGENT_PROVIDER=openai GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY
  export GJ_AGENT_MODEL="${GJ_REVIEW_MODEL:-gpt-6-luna}"
  export GJ_AGENT_SELECTION_REVIEWS=true GJ_AGENT_SELECTION_PROVIDER=typesafe
  export GJ_AGENT_SELECTION_MODEL="${GJ_REVIEW_SELECTOR:-jev-latest}"
  export GJ_AGENT_SELECTION_API_KEY_ENV=TYPESAFE_API_KEY
  echo "Live MRR walkthrough using $GJ_AGENT_MODEL and $GJ_AGENT_SELECTION_MODEL"
  exec ./deeporg serve --demo
) >"$scratch/server.log" 2>&1 &
server_pid=$!
echo "Checking SaaS Ops on 127.0.0.1:$port"
ready=false
for attempt in {1..60}; do
  if ! kill -0 "$server_pid" 2>/dev/null; then
    tail -20 "$scratch/server.log" >&2
    exit 1
  fi
  if curl -fsS "http://127.0.0.1:$port/api/v1/console/bootstrap" >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 1
done
if [[ "$ready" != true ]]; then
  echo "The demo server did not become ready." >&2
  exit 1
fi
node "$repo/scripts/agent-mrr-demo-eval.mjs" "http://127.0.0.1:$port"
