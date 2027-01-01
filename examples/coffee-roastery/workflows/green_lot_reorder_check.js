// @graphjin-workflow {"description":"Check visible green lots or a supplied green_lots array against reorder thresholds."}
function main(input) {
  function decision(lot, urgency) {
    return {
      green_lot_id: lot.id,
      lot_code: lot.lot_code,
      remaining_kg: Number(lot.remaining_kg),
      reorder: urgency !== "ok",
      urgency,
    };
  }
  if (input.green_lots !== undefined) {
    return input.green_lots.map(lot => {
      const kg = Number(lot.remaining_kg);
      if (lot.remaining_kg == null || !Number.isFinite(kg)) throw new Error("Missing remaining_kg");
      return decision(lot, kg < 500 ? "urgent" : kg < 800 ? "soon" : "ok");
    });
  }
  const { data, errors } = gj.tools.executeSavedQuery({ name: "green_lot_stock" });
  if (errors?.length || !data) throw new Error("Could not check green lot stock");
  const lots = [
    ...data.urgent.map(lot => decision(lot, "urgent")),
    ...data.soon.map(lot => decision(lot, "soon")),
    ...data.stocked.map(lot => decision(lot, "ok")),
  ];
  if (lots.length !== data.checked[0].count_id) throw new Error("Incomplete green lot inventory");
  return lots;
}
