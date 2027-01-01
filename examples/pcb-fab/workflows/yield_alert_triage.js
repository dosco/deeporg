// @graphjin-workflow {"description":"Find weak yields and the largest defect count across the visible warehouse or an explicit pair of arrays."}
function main(input) {
  const { yields, defects } = input;
  const supplied = yields !== undefined || defects !== undefined;
  let weakYield, topDefect;
  if (supplied) {
    if (!Array.isArray(yields) || !Array.isArray(defects)) {
      throw new Error("Provide both yields and defects");
    }
    weakYield = yields.filter(row => row.yield_pct != null && Number(row.yield_pct) < 88)
      .map(row => ({ layer_count: row.layer_count, yield_pct: row.yield_pct }));
    topDefect = defects.slice().sort((a, b) => Number(b.defect_count) - Number(a.defect_count))[0];
  } else {
    const { data, errors } = gj.tools.executeSavedQuery({ name: "yield_alerts" });
    if (errors?.length || !data) throw new Error("Could not read warehouse yields");
    weakYield = data.weak;
    if (weakYield.length !== data.weak_count[0].count_id) {
      throw new Error("Incomplete yield results. Page the weak yields before acting.");
    }
    topDefect = data.top_defect[0];
  }
  return {
    scope: supplied ? "supplied" : "database",
    weak_yield: weakYield,
    top_defect: topDefect || null,
    recommendation: weakYield.length
      ? "triage plating and drill controls before releasing more 8-layer starts"
      : "no weak yields in checked records",
  };
}
