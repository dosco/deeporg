// @deeporg-checkpoint {"next":"dunning_resolution","route":"Finance","question":"How should we handle failed invoices after three or more attempts in this batch?","options":["Escalate to the account manager","Hold for Finance"]}
function main(input) {
  const invoices = input.invoices || input.event?.data_json?.invoices;
  if (!Array.isArray(invoices)) throw new Error("Provide an invoices array");
  const failed = invoices.filter((invoice) => invoice.status === "failed");
  return {
    retry_candidates: failed.filter((invoice) => invoice.attempts < 3).map((invoice) => invoice.id),
    needs_decision: failed.filter((invoice) => invoice.attempts >= 3).map((invoice) => invoice.id),
  };
}
