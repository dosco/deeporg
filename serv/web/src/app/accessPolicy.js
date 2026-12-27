// Build the server's atomic edit batch from the console draft. The baseline
// stays pinned to the revision the admin started editing.
function equal(left, right) {
  if (Object.is(left, right)) return true;
  if (!left || !right || typeof left !== "object" || typeof right !== "object") return false;
  const keys = Object.keys(left);
  return keys.length === Object.keys(right).length
    && keys.every((key) => Object.hasOwn(right, key) && equal(left[key], right[key]));
}

function mapChanges(previous = {}, next = {}) {
  const entries = [];
  for (const id of new Set([...Object.keys(previous || {}), ...Object.keys(next || {})])) {
    const before = previous?.[id];
    const after = next?.[id];
    if (!equal(before, after)) entries.push([id, after ?? null]);
  }
  return entries;
}

export function accessPatch(baseline, draft, comment = "", memberships = []) {
  const result = { version: baseline.version, comment };
  if ((baseline.description || "") !== (draft.description || "")) result.description = draft.description || "";
  if ((baseline.default_label || "") !== (draft.default_label || "")) result.default_label = draft.default_label || "";
  const ceiling = ({ source_ceiling, label_roles }) => ({
    source_ceiling: source_ceiling || {}, label_roles: label_roles || [],
  });
  if (!equal(ceiling(baseline), ceiling(draft))) result.ceiling = ceiling(draft);
  const byID = (items) => Object.fromEntries((items || []).map((item) => [item.id, item]));
  for (const [id, label] of mapChanges(byID(baseline.labels), byID(draft.labels))) {
    if (label) (result.labels ||= []).push(label);
    else (result.remove_labels ||= []).push(id);
  }
  const assignments = mapChanges(baseline.assignments, draft.assignments);
  if (assignments.length) result.assignments = Object.fromEntries(assignments);
  const oldTeams = byID(baseline.teams);
  for (const team of draft.teams || []) {
    const { members, ...metadata } = team;
    const { members: oldMembers, ...oldMetadata } = oldTeams[team.id] || {};
    if (!equal(metadata, oldMetadata)) (result.teams ||= []).push(metadata);
    if (!team.archived) {
      for (const [membership_id, rights] of mapChanges(oldMembers, members)) {
        (result.team_members ||= []).push({ team_id: team.id, membership_id, rights });
      }
    }
  }
  if (memberships.length) result.memberships = memberships;
  return result;
}
