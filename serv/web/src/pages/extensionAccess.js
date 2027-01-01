const typeNames = { bot: "Bot", skill: "Skill", mcp: "MCP connector", instruction: "Instructions", knowledge: "Knowledge", builtin: "Built-in tool" };
export function kindName(item) { return item.kind === "blueprint" ? "Blueprint" : typeNames[item.kind] || "Capability"; }
export function capabilityTitle(item) {
  return item.kind === "builtin" ? ({ remember: "Save memories", follow_up: "Schedule follow-ups" }[item.name] || item.name) : item.name;
}

export const healthLabels = {
  cancelled: "Cancelled", healthy: "Healthy", unchecked: "Not checked yet", tools_changed: "Tools changed · reconnect",
  sign_in: "Sign in again", timeout: "Check timed out", unavailable: "Provider unavailable", access_changed: "Access changed",
};
export function accessHealth(item) {
  if (!item.manage && ["installation", "account"].includes(item.credential_scope)) {
    if (item.health === "sign_in") return "Shared sign-in needs attention";
    if (item.health === "tools_changed") return "Shared tools changed";
  }
  return healthLabels[item.health];
}

export const restrictions = {
  builtin_unavailable: "This tool is disabled in the server settings.",
  suspended_installation: "A setup admin suspended this capability across all accounts.",
  suspended_account: "An account admin suspended this capability for this account.",
  managed_only: "Setup requires an approved server. Recommend this connector to an account admin.",
  shared_only: "Setup allows shared connections only. Ask an admin to connect.",
  tools_blocked: "The selected tools are blocked by admin policy.",
};

export const targets = { default: "Primary bot only", custom: "All custom bots", selected: "Selected custom bots", all: "Primary bot and all custom bots" };
export const botTargets = { required: "Required", default: "Added by default", available: "Available to add" };
export const scopes = { installation: "Installation", account: "Account", personal: "Personal" };
export const owners = { personal: "Each user", account: "Account admin", installation: "Setup admin" };
export const managers = { personal: "You", account: "Account admin", installation: "Setup admin" };

export function connectionName(item) {
  if (item.credential_scope === "installation") return "Shared across all accounts";
  if (item.credential_scope === "account") return "Shared in this account";
  return item.auth === "none" ? "Your tool selection" : "Your own sign-in";
}

export function botExtensionSummary(item) {
  if (item.blocked) return restrictions[item.blocked];
  if (item.tools_blocked) return restrictions.tools_blocked;
  if (item.health && !["unchecked", "healthy"].includes(item.health.status)) return healthLabels[item.health.status];
  if (item.kind === "skill") return item.scope === "personal" ? "Personal skill" : "Skill";
  if (item.kind !== "mcp") return kindName(item);
  const state = item.connected ? "Connected" : item.connection_locked ? "Waiting for admin" : item.revision ? "Choose tools" : "Connect in Bots";
  return "MCP · " + connectionName(item) + " · " + state + (item.write_count ? " · Writes require approval" : "");
}

export function audienceName(item, options) {
  if (item.scope === "personal") return "Only you";
  if (item.scope === "installation") return "All accounts";
  if (item.audience !== "labels") return "Everyone in " + (options?.name || "this account");
  if (!options) return "Your access label";
  return options.labels.filter((label) => item.label_ids?.includes(label.id)).map((label) => label.name).join(", ") || "No active labels";
}

export function availability(item, setup) {
  if (item.inactive) return ["Inactive", "muted"];
  if (item.blocked === "builtin_unavailable") return ["Unavailable", "warning"];
  if (item.blocked) return [item.blocked.startsWith("suspended") ? "Suspended" : "Blocked by setup", "warning"];
  if (item.restricted) return ["Manage only", "warning"];
  if (item.kind === "bot") return [setup ? botTargets[item.target] : item.assigned ? "In my bots" : "Available to add", "success"];
  if (item.kind !== "mcp") return [item.target === "selected" ? "Available to select" : "Available", "success"];
  if (setup && item.connection_locked) return [item.credential_scope === "account" ? "Per account" : "Per user", "info"];
  if (item.health && !["healthy", "unchecked"].includes(item.health.status)) return [healthLabels[item.health.status], "warning"];
  if (item.tools_blocked) return ["Tools blocked", "warning"];
  if (item.connected) return ["Connected", "success"];
  if (item.connection_locked) return ["Waiting for admin", "warning"];
  return [item.revision ? "Choose tools" : "Not connected", "warning"];
}


export function invalidToolNames(names = [], inherited) {
  return names.length > 100 || names.some((name) => !/^[A-Za-z0-9_.-]{1,100}$/.test(name) || (inherited && !inherited.includes(name)));
}
