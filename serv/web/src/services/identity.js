import { useConsole } from "../components/Layout/console-context";

// Only use the principal and account verified during bootstrap.
export function useOperatorIdentity() {
  const { bootstrap } = useConsole();
  return {
    userId: bootstrap?.identity?.user_ref || "",
    role: bootstrap?.identity?.role || "",
    accountId: bootstrap?.account?.id || bootstrap?.scope?.account_id || "",
  };
}

export function operatorIdentityKey(identity) {
  return JSON.stringify([identity?.userId, identity?.role, identity?.accountId]);
}

export function hasOperatorIdentity(identity) {
  return Boolean(identity?.userId);
}
