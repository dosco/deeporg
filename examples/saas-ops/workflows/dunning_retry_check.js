// @graphjin-workflow {"description":"Check failed payments visible to the caller. An explicit invoices array checks only that supplied batch."}
function main(input) {
  let checked, retry, escalate;
  const supplied = Object.prototype.hasOwnProperty.call(input, "invoices");
  if (supplied) {
    if (!Array.isArray(input.invoices) || input.invoices.some(row =>
      !row || row.id == null || !row.status ||
      (row.status === "failed" && !Number.isInteger(row.attempts)))) {
      throw new Error("Expected invoices with id, status and failed payment attempts");
    }
    checked = input.invoices.length;
    const failed = input.invoices.filter(row => row.status === "failed");
    retry = failed.filter(row => row.attempts < 3);
    escalate = failed.filter(row => row.attempts >= 3);
  } else {
    const { data, errors } = gj.tools.executeSavedQuery({ name: "failed_payment_actions" });
    if (errors?.length || !data) throw new Error("Could not read failed payments");
    checked = data.checked[0].count_id;
    retry = data.retry;
    escalate = data.escalate;
    if (retry.length !== data.retry_count[0].count_id ||
        escalate.length !== data.escalation_count[0].count_id) {
      throw new Error("Incomplete payment results. Page the failed invoices before acting.");
    }
  }
  return {
    scope: supplied ? "supplied" : "database",
    invoices_checked: checked,
    failed_invoices: retry.length + escalate.length,
    retry_ids: retry.map(row => row.id),
    escalate_ids: escalate.map(row => row.id),
    recommendation: retry.length + escalate.length === 0
      ? "no failed payments in checked invoices"
      : "retry " + retry.length + " failed payments" +
        (escalate.length ? "; escalate " + escalate.length + " to the account manager" : ""),
  };
}
