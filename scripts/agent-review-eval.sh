#!/usr/bin/env bash
# Run the review evaluations on isolated synthetic data. The only network
# calls are to the model providers. Supply keys in the environment or .env.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/agent-eval-models.sh
load_eval_key OPENAI_API_KEY
export GJ_REVIEW_LIVE=1
export GJ_REVIEW_MODEL="${GJ_REVIEW_MODEL:-gpt-6-luna}"
if [[ "${GJ_AGENT_SELECTION_REVIEWS:-false}" == true ]]; then load_eval_selection; fi
for package in agent serv; do
  (cd "$package" && go test -v -timeout 12m -count="${GJ_REVIEW_REPEATS:-1}" -run '^Test(LiveReview|KnowledgeQuestion$|KnowledgeRoutine$)')
done
