#!/usr/bin/env bash
# Run the review evaluations on isolated synthetic data. The only network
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
export GJ_REVIEW_LIVE=1
export GJ_REVIEW_MODEL="${GJ_REVIEW_MODEL:-gpt-6-luna}"
export GJ_REVIEW_SELECTOR="${GJ_REVIEW_SELECTOR:-jev-latest}"
: "${OPENAI_API_KEY:?Set OPENAI_API_KEY for the lead and worker}"
if [[ "$GJ_REVIEW_SELECTOR" != lead ]]; then
  : "${TYPESAFE_API_KEY:?Set TYPESAFE_API_KEY or GJ_REVIEW_SELECTOR=lead}"
fi
for package in agent serv; do
  (cd "$package" && go test -v -timeout 12m -count="${GJ_REVIEW_REPEATS:-1}" -run '^Test(LiveReview|KnowledgeQuestion$|KnowledgeRoutine$)')
done
