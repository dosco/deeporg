#!/usr/bin/env bash
# Run the paired document evaluations on isolated synthetic data. The only network
# calls are to the model providers. Supply keys in the environment or .env.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/agent-eval-models.sh
load_eval_key OPENAI_API_KEY
export GJ_DOCUMENT_LIVE=1
export GJ_DOCUMENT_MODEL="${GJ_DOCUMENT_MODEL:-gpt-6-luna}"
if [[ "${GJ_AGENT_SELECTION_DOCUMENTS:-false}" == true ]]; then
  load_eval_selection
else
  echo "Comparing both authors without a separate decision model"
fi
export GJ_DOCUMENT_REPORT="${GJ_DOCUMENT_REPORT:-$PWD/.graphjin-evals/documents/$(date -u +%Y%m%dT%H%M%SZ)-$$.json}"
mkdir -p "$(dirname "$GJ_DOCUMENT_REPORT")"
echo "Document trials will be saved to $GJ_DOCUMENT_REPORT"
result=0
go test -v -timeout 30m -count=1 -run '^TestLiveDocumentPaired$' ./agent || result=1
go test -v -timeout 10m -count=1 -run '^TestLiveDocument(Thread|Forms|Collaboration|Realtime|Conversation|MixedPermissions|SectionEdit|Investigation|Rolling|Refresh|Schedule|Maintenance|Workspace|Batch|Replay)$' ./serv || result=1
exit "$result"
