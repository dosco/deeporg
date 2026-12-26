#!/usr/bin/env bash
# Runs the live lifecycle in the first account by default. Set
# GJ_FIRST_ROUTINE_ACCOUNT=finance to run it in a separately created account.
set -euo pipefail
cd "$(dirname "$0")/.."
repo="$(pwd)"
case "${GJ_FIRST_ROUTINE_ACCOUNT:-initial}" in
  initial|finance) ;;
  *) echo "GJ_FIRST_ROUTINE_ACCOUNT must be initial or finance." >&2; exit 2 ;;
esac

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
command -v sqlite3 >/dev/null

scratch="$(mktemp -d "${TMPDIR:-/tmp}/deeporg-first-routine.XXXXXX")"
server_pid=""
cleanup() {
  if [[ -n "$server_pid" ]]; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  echo "First routine evaluation logs and isolated data are in $scratch"
}
trap cleanup EXIT

sqlite3 "$scratch/customer.sqlite" <<'SQL'
CREATE TABLE receivables (id INTEGER PRIMARY KEY, payment_state TEXT NOT NULL, amount_cents INTEGER NOT NULL);
INSERT INTO receivables VALUES
  (1, 'overdue', 3100), (2, 'paid', 120000), (3, 'overdue', 7400),
  (4, 'pending', 20000), (5, 'overdue', 1250);
SQL
port="$(node --input-type=module -e 'import net from "node:net"; const s = net.createServer(); s.listen(0, "127.0.0.1", () => { console.log(s.address().port); s.close(); });')"
go build -o "$scratch/deeporg" ./cmd
(
  cd "$scratch"
  unset GO_ENV DEEPORG_STORE DEEPORG_SECRET_KEY
  unset DEEPORG_CONFIG
  export DEEPORG_STORE="$scratch/store.db" DEEPORG_SECRET_KEY="$(openssl rand -hex 32)" DEEPORG_LISTEN="127.0.0.1:$port"
  export GJ_AGENT_SELECTION_REVIEWS=true GJ_AGENT_SELECTION_PROVIDER=typesafe
  export GJ_AGENT_SELECTION_MODEL=jev-latest GJ_AGENT_SELECTION_API_KEY_ENV=TYPESAFE_API_KEY
  export GJ_ARTIFACTS_POLL_SECONDS=2
  exec ./deeporg serve
) >"$scratch/server.log" 2>&1 &
server_pid=$!

node "$repo/scripts/agent-first-routine-eval.mjs" "http://127.0.0.1:$port" "$scratch"
