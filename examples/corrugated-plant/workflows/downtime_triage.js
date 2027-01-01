// @graphjin-workflow {"description":"Count unresolved downtime and quality holds across the visible plant or in an explicit pair of arrays."}
function main(input) {
  const { downtime_events: events, quality_holds: holds } = input;
  const supplied = events !== undefined || holds !== undefined;
  let eventCount, holdCount, severe, unreleased;
  if (supplied) {
    if (!Array.isArray(events) || !Array.isArray(holds)) {
      throw new Error("Provide both downtime_events and quality_holds");
    }
    eventCount = events.length;
    holdCount = holds.length;
    severe = events.filter(event => event.status !== "closed" && event.severity !== "normal").length;
    unreleased = holds.filter(hold => hold.status !== "released").length;
  } else {
    const { data, errors } = gj.tools.executeSavedQuery({ name: "downtime_counts" });
    if (errors?.length || !data) throw new Error("Could not check plant downtime");
    eventCount = data.events[0].count_id;
    holdCount = data.holds[0].count_id;
    severe = data.severe[0].count_id;
    unreleased = data.unreleased[0].count_id;
    if (![eventCount, holdCount, severe, unreleased].every(Number.isInteger)) {
      throw new Error("Missing downtime or quality counts");
    }
  }
  return {
    scope: supplied ? "supplied" : "database",
    downtime_events_checked: eventCount,
    quality_holds_checked: holdCount,
    severe_open_downtime: severe,
    open_quality_holds: unreleased,
    recommendation: severe > 0 || unreleased > 0
      ? "dispatch maintenance and QA before releasing the next run"
      : "no elevated downtime or quality holds in checked records",
  };
}
