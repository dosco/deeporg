import { preferredAccount, setActiveAccount } from "./accounts";
import { fetchJSON } from "./graphql";

export async function fetchConsoleBootstrap() {
  try {
    const legacy = await fetchJSON("/api/v1/console/bootstrap", { account: "" });
    if (!legacy.account_directory || !legacy.identity?.authenticated) {
      setActiveAccount("");
      return legacy;
    }
    const directory = await fetchJSON("/api/v1/accounts");
    const accounts = directory.accounts || [];
    const preferred = preferredAccount();
    if (!accounts.length) {
      if (directory.user_id !== "0") return { ...legacy, directory, accountUnavailable: true };
      setActiveAccount("");
      return legacy;
    }
    const selected = preferred ? accounts.find((item) => item.id === preferred) : accounts[0];
    if (!selected) return { ...legacy, directory, accountUnavailable: true };
    try {
      const scoped = await fetchJSON("/api/v1/console/bootstrap", { account: selected.id });
      setActiveAccount(selected.id);
      return { ...scoped, directory, account: selected };
    } catch (error) {
      if (error.status === 403 || error.status === 404) return { ...legacy, directory, accountUnavailable: true };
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
