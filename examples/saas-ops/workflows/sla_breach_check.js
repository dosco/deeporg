// @graphjin-workflow {"description":"Check visible open tickets at the current time or an explicit reference_time. A supplied tickets array requires reference_time and checks only that batch."}
function main(input) {
  const supplied = Object.prototype.hasOwnProperty.call(input, "tickets");
  const reference = !supplied && input.reference_time === undefined
    ? new Date().toISOString() : input.reference_time;
  function instant(value) {
    if (typeof value !== "string" || !/(Z|[+-]\d\d:\d\d)$/.test(value) || !Number.isFinite(Date.parse(value))) {
      throw new Error("Expected an ISO timestamp with time zone for reference_time and open ticket deadlines");
    }
    return Date.parse(value);
  }
  const at = instant(reference);
  let checked, open, breached;
  if (supplied) {
    if (!Array.isArray(input.tickets) || input.tickets.some(row => !row || row.id == null || !row.status)) {
      throw new Error("Expected tickets with id and status");
    }
    checked = input.tickets.length;
    const active = input.tickets.filter(row => row.status === "open");
    open = active.length;
    breached = active.filter(row => instant(row.sla_due_at) < at);
  } else {
    const { data, errors } = gj.tools.executeSavedQuery({
      name: "overdue_tickets",
      variables: { reference_time: new Date(at).toISOString().replace(".000Z", "Z") },
    });
    if (errors?.length || !data) throw new Error("Could not read ticket deadlines");
    checked = data.checked[0].count_id;
    open = data.open_count[0].count_id;
    breached = data.breached;
    if (breached.length !== data.breach_count[0].count_id) {
      throw new Error("Incomplete ticket results. Page the overdue tickets before acting.");
    }
  }
  const ids = breached.map(row => row.id);
  return {
    scope: supplied ? "supplied" : "database",
    tickets_checked: checked,
    open_tickets: open,
    breached_ids: ids,
    recommendation: ids.length
      ? "sla breach: tickets " + ids.join(", ") + " are past due — escalate to the on-call lead"
      : "no SLA breaches in checked tickets",
  };
}
