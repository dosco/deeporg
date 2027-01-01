#!/usr/bin/env bash
# Isolated synthetic SQLite installations. Only --framework-local runs offline.
set -euo pipefail
cd "$(dirname "$0")/.."
unset GJ_PERMISSIONS_FRAMEWORK_PAIRED GJ_PERMISSIONS_COMPARE
if [[ "${1:-}" == "--framework-paired" ]]; then
  export GJ_PERMISSIONS_FRAMEWORK_PAIRED=1
  shift
  set -- --framework "$@"
fi
if [[ "${1:-}" == "--framework" || "${1:-}" == "--framework-local" ]]; then
  if (( $# > 2 )) || { (( $# == 2 )) && [[ ! $2 =~ ^(0[1-9]|[1-4][0-9]|50|G[1-4]|B[1-3]|D[1-5]|P1)$ ]]; }; then
    echo "Choose one case from 01–50, G1–G4, B1–B3, D1–D5 or P1, or omit the ID for all cases." >&2
    exit 2
  fi
  framework_run="^TestPermissionFrameworkEndToEnd$/^${2:-.*}$"
  if [[ $1 == "--framework-local" ]]; then
    unset GJ_PERMISSIONS_LIVE GJ_PERMISSIONS_FRAMEWORK_LIVE
    exec go test ./serv -count=1 -timeout 15m -v -run "$framework_run"
  fi
fi
export GJ_AGENT_PROVIDER="${GJ_AGENT_PROVIDER:-openai}"
export GJ_AGENT_MODEL="${GJ_AGENT_MODEL:-gpt-6-luna}"
export GJ_AGENT_API_KEY_ENV="${GJ_AGENT_API_KEY_ENV:-OPENAI_API_KEY}"
source scripts/agent-eval-models.sh
load_eval_key "$GJ_AGENT_API_KEY_ENV"
selection="${GJ_AGENT_SELECTION_PERMISSIONS:-}"
if [[ -z $selection && -n ${GJ_AGENT_SELECTION_PROVIDER:-} && -n ${GJ_AGENT_SELECTION_MODEL:-} && -n ${GJ_AGENT_SELECTION_API_KEY_ENV:-} ]]; then
  selection=true
fi
if [[ $selection == true ]]; then
  load_eval_selection
elif [[ ${GJ_PERMISSIONS_FRAMEWORK_PAIRED:-} == 1 || ${1:-} == --compare ]]; then
  echo "Comparison requires a configured Ax selection profile with permission lookups enabled." >&2
  exit 2
fi
export GJ_PERMISSIONS_LIVE=1
if [[ "${1:-}" == "--history" ]]; then
  exec go test ./serv -count=1 -timeout 6m -v -run '^TestPermissionHistoryLive$'
fi
if [[ "${1:-}" == "--framework" ]]; then
  export GJ_PERMISSIONS_FRAMEWORK_LIVE=1
  exec go test ./serv -count=1 -timeout 25m -v -run "$framework_run"
fi
if [[ "${1:-}" == "--compare" ]]; then
  export GJ_PERMISSIONS_COMPARE=1
  exec go test ./serv -v -timeout 10m -count=1 -run '^TestLivePermissionLookups$'
fi
if [[ "${1:-}" == "--trial" ]]; then
  dir="$(mktemp -d)"
  export GJ_PERMISSIONS_TRIAL="$dir/trial.html"
  node serv/web/usability/build.mjs "$GJ_PERMISSIONS_TRIAL" --live
  exec go test ./serv -v -timeout 8h5m -count=1 -run '^TestPermissionsTrialServer$'
fi
go test ./serv -v -timeout 15m -count=1 -run "^TestLivePermissionsDecisions$/${1:-.*}"
