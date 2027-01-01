import { preferredAccount, setActiveAccount } from "./accounts";
import { fetchJSON } from "./graphql";

export async function fetchConsoleBootstrap({ signal } = {}) {
  try {
    const initial = await fetchJSON("/api/v1/console/bootstrap", { account: "", signal });
    signal?.throwIfAborted();
    if (!initial.account_directory || !initial.identity?.authenticated) {
      setActiveAccount("");
      return initial;
    }
    const directory = await fetchJSON("/api/v1/accounts", { signal });
    signal?.throwIfAborted();
    const accounts = directory.accounts || [];
    const preferred = preferredAccount();
    const selected = preferred ? accounts.find((item) => item.id === preferred) : accounts[0];
    if (!selected) {
      setActiveAccount("", { preservePreference: true });
      return { ...initial, directory, accountUnavailable: true };
    }
    try {
      const scoped = await fetchJSON("/api/v1/console/bootstrap", { account: selected.id, signal });
      signal?.throwIfAborted();
      setActiveAccount(selected.id);
      return { ...scoped, setup: initial.setup || scoped.setup, manage: initial.manage, directory, account: selected };
    } catch (error) {
      signal?.throwIfAborted();
      if (error.status === 403 || error.status === 404) {
        setActiveAccount("", { preservePreference: true });
        return { ...initial, directory, accountUnavailable: true };
      }
      throw error;
    }
  } catch (error) {
    signal?.throwIfAborted();
    if (error?.status === 404) {
      return {
        schema_version: "1",
        workspaces: [
          { id: "user", default_path: "/user/agent", capabilities: [] },
          { id: "admin", default_path: "/admin/runtime", capabilities: [] },
        ],
        features: [],
      };
    }
    throw error;
  }
}
