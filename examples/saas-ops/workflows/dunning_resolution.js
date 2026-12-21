// @deeporg-resume
function main({ state, answer, choice_index }) {
  // A recommendation only. No payment or message is sent.
  return {
    decision: answer,
    retry_candidates: state.retry_candidates,
    account_manager: choice_index === 0 ? state.needs_decision : [],
    finance_hold: choice_index === 1 ? state.needs_decision : [],
  };
}
