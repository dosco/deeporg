import { navigate } from "@/app/history";

// This preference belongs to this tab. The server authorizes the numeric
// account in every request, including when an old link or tab is reopened.
const preferenceKey = "deeporg.v4.account";
const scopedResources = /^(graphql|console\/(?:bootstrap|pulse)|agent|access\/(?:requests|grants)|watches|watch-events|notifications|routines|rest)(?:[/?]|$)/;
const numericID = /^[1-9][0-9]*$/;
let activeAccount = "";

export function preferredAccount() {
  try {
    const linked = new URLSearchParams(window.location.search).get("account");
    if (numericID.test(linked || "")) return linked;
    return sessionStorage.getItem(preferenceKey) || activeAccount;
  } catch {
    return activeAccount;
  }
}

export function setActiveAccount(id, { preservePreference = false } = {}) {
  activeAccount = numericID.test(id || "") ? id : "";
  const url = new URL(window.location.href);
  try {
    if (!activeAccount) {
      if (!preservePreference) sessionStorage.removeItem(preferenceKey);
      return;
    }
    sessionStorage.setItem(preferenceKey, activeAccount);
    // A decision result uses the originating account to validate the link
    // after bootstrap and on refresh. Keep that binding in the URL.
    const decision = url.pathname === "/user/pulse" && url.searchParams.has("result");
    if (!decision && url.searchParams.get("account") === activeAccount) {
      url.searchParams.delete("account");
      navigate(url, { replace: true });
    }
  } catch { /* Keep the selection in memory when tab storage is disabled. */ }
}

export function accountURL(url, account = activeAccount) {
  const path = url.startsWith("/api/v1/") ? url.slice("/api/v1/".length) : "";
  return account && numericID.test(account) && scopedResources.test(path)
    ? "/api/v1/accounts/" + account + "/" + path : url;
}

export function openAccount(account, path = "/") {
  if (!numericID.test(account || "")) return;
  window.location.assign(accountPage(account, path));
}

export function accountPage(account, path) {
  if (!account) return path;
  const url = new URL(path, window.location.origin);
  if (url.origin !== window.location.origin) return "/user/agent";
  url.searchParams.set("account", account);
  return url.pathname + url.search + url.hash;
}

export async function inboxRows(accounts, load) {
  if (!accounts?.length) return load();
  const batches = await Promise.all(accounts.map(async (account) => {
    try {
      const rows = await load(account.id);
      return rows.map((row) => ({ ...row, workspace_id: account.id, workspace_name: account.name }));
    } catch (error) {
      // The directory and the resource are independently authorized.
      if (error.status === 401 || error.status === 403 || error.status === 404) return [];
      throw error;
    }
  }));
  return batches.flat().sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at));
}

export function inboxMemberships(accounts) {
  return accounts?.map(({ id, membership_id }) => [id, membership_id]);
}
