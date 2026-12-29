export const targets = { default: "Default lead only", custom: "All custom bots", selected: "Selected custom bots", all: "Default lead and all custom bots" };
export const scopes = { installation: "Installation", account: "Account", personal: "Personal" };
export const owners = { personal: "Each user", account: "Account admin", installation: "Setup admin" };
export const managers = { personal: "You", account: "Account admin", installation: "Setup admin" };

export function connectionName(item) {
  if (item.credential_scope === "installation") return "Shared across all accounts";
  if (item.credential_scope === "account") return "Shared in this account";
  return item.auth === "none" ? "Your tool selection" : "Your own sign-in";
}

export function botExtensionSummary(item) {
  if (item.kind === "skill") return item.scope === "personal" ? "Personal skill" : "Skill";
  const state = item.connected ? "Connected" : item.connection_locked ? "Waiting for admin" : item.revision ? "Choose tools" : "Connect in Bots";
  return "MCP · " + connectionName(item) + " · " + state;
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
  if (item.restricted) return ["Manage only", "warning"];
  if (item.kind === "skill") return [item.target === "selected" ? "Available to select" : "Available", "success"];
  if (setup && item.connection_locked) return [item.credential_scope === "account" ? "Per account" : "Per user", "info"];
  if (item.connected) return ["Connected", "success"];
  if (item.connection_locked) return ["Waiting for admin", "warning"];
  return [item.revision ? "Choose tools" : "Not connected", "warning"];
}
