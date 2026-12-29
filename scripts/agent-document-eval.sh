#!/usr/bin/env bash
# Run the paired document evaluations on isolated synthetic data. The only network
# calls are to the model providers. Supply keys in the environment or .env.
set -euo pipefail
cd "$(dirname "$0")/.."
for name in OPENAI_API_KEY TYPESAFE_API_KEY; do
  if [[ -z "${!name:-}" && -f .env ]]; then
    value="$(sed -n "s/^${name}=//p" .env | head -1)"
    value="${value%\"}"; value="${value#\"}"
    value="${value%\'}"; value="${value#\'}"
    export "$name=$value"
  fi
done
export GJ_DOCUMENT_LIVE=1
export GJ_DOCUMENT_MODEL="${GJ_DOCUMENT_MODEL:-gpt-6-luna}"
export GJ_DOCUMENT_SELECTOR="${GJ_DOCUMENT_SELECTOR:-jev-latest}"
: "${OPENAI_API_KEY:?Set OPENAI_API_KEY for document authoring}"
case "${GJ_DOCUMENT_JEV:-auto}" in
  auto) if [[ -z "${TYPESAFE_API_KEY:-}" ]]; then export GJ_DOCUMENT_JEV=off; fi ;;
  off) ;;
  required) : "${TYPESAFE_API_KEY:?Set TYPESAFE_API_KEY to require the Jev arms}" ;;
  *) echo "GJ_DOCUMENT_JEV must be auto, off or required" >&2; exit 1 ;;
esac
if [[ "${GJ_DOCUMENT_JEV:-}" == off ]]; then echo "Comparing both authors without Jev"; fi
export GJ_DOCUMENT_REPORT="${GJ_DOCUMENT_REPORT:-$PWD/.graphjin-evals/documents/$(date -u +%Y%m%dT%H%M%SZ)-$$.json}"
mkdir -p "$(dirname "$GJ_DOCUMENT_REPORT")"
echo "Document trials will be saved to $GJ_DOCUMENT_REPORT"
result=0
go test -v -timeout 30m -count=1 -run '^TestLiveDocumentPaired$' ./agent || result=1
go test -v -timeout 10m -count=1 -run '^TestLiveDocument(Thread|Forms|Collaboration|Realtime|Conversation|Investigation|Rolling|Refresh|Schedule|Maintenance|Workspace|Batch|Replay)$' ./serv || result=1
exit "$result"
