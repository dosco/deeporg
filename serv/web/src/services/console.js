import { preferredAccount, setActiveAccount } from "./accounts";
import { fetchJSON } from "./graphql";

export async function fetchConsoleBootstrap() {
  try {
    const initial = await fetchJSON("/api/v1/console/bootstrap", { account: "" });
    if (!initial.account_directory || !initial.identity?.authenticated) {
      setActiveAccount("");
      return initial;
    }
    const directory = await fetchJSON("/api/v1/accounts");
    const accounts = directory.accounts || [];
    const preferred = preferredAccount();
    const selected = preferred ? accounts.find((item) => item.id === preferred) : accounts[0];
    if (!selected) {
      setActiveAccount("", { preservePreference: true });
      return { ...initial, directory, accountUnavailable: true };
    }
    try {
      const scoped = await fetchJSON("/api/v1/console/bootstrap", { account: selected.id });
      setActiveAccount(selected.id);
      return { ...scoped, manage: initial.manage, directory, account: selected };
    } catch (error) {
      if (error.status === 403 || error.status === 404) {
        setActiveAccount("", { preservePreference: true });
        return { ...initial, directory, accountUnavailable: true };
      }
      throw error;
    }
  } catch (error) {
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
