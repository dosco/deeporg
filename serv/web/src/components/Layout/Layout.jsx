import React from "react";
import { useQuery, useQueryClient } from "@/lib/query";
import { Link, useLocation, useNavigate } from "@/app/router";

import { CopyButton } from "@/components/ui/copy-button";
import Header from "./Header";
import { openAccount, preferredAccount } from "@/services/accounts";
import { ConsoleProvider } from "./console-context";
import { RailSlotProvider } from "./rail-slot";
import { routeDefinition } from "@/app/workspaces";
import { cn } from "@/lib/utils";
import { fetchConsoleBootstrap } from "@/services/console";
import { useConsoleEvents } from "@/services/console-events";
import { SKIP_MODEL_KEY, setupState, signInState } from "@/services/session";
import ConnectApprove from "@/pages/ConnectApprove";
import AccountInvite from "@/pages/AccountInvite";
import Invite from "@/pages/Invite";
import Setup from "@/pages/Setup";
import SetupDatabase from "@/pages/SetupDatabase";
import SetupModel from "@/pages/SetupModel";

// The admin can leave a setup step for later. That choice lasts for this
// browser tab; the step comes back the next time the console is opened.
const SKIP_DATABASE_KEY = "deeporg.setup.skipDatabase";

function stepSkipped(key) {
  try {
    return sessionStorage.getItem(key) === "1";
  } catch {
    return false;
  }
}

function rememberSkip(key) {
  try {
    sessionStorage.setItem(key, "1");
  } catch {
    // Private windows may refuse storage; skipping still works for this page.
  }
}

const Layout = ({ children }) => {
  const location = useLocation();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  // Access invalidation can remount the editor before its PATCH returns.
  // Keep only the result of the latest save outside that editor.
  const [accessSave, setAccessSave] = React.useState(null);
  const beginAccessSave = React.useCallback((scope, owner) => {
    const operation = { scope, owner };
    setAccessSave(operation);
    return (revision) => {
      setAccessSave(current => current === operation && revision ? { ...operation, revision } :
        current === operation ? null : current);
    };
  }, []);

  const [skippedDatabase, setSkippedDatabase] = React.useState(() => stepSkipped(SKIP_DATABASE_KEY));
  const [skippedModel, setSkippedModel] = React.useState(() => stepSkipped(SKIP_MODEL_KEY));
  const bootstrapQuery = useQuery({
    queryKey: ["console-bootstrap", preferredAccount()],
    queryFn: fetchConsoleBootstrap,
    staleTime: 30000,
    retry: 1,
  });
  const accountInvitation = location.pathname === "/invite/account";
  useConsoleEvents(accountInvitation ? undefined : bootstrapQuery.data);
  const route = routeDefinition(location.pathname);
  // Keep the installation access draft in this tab while the console clears
  // and reauthorizes its data. The editor checks the verified owner on reuse.
  const [installationAccessDraft, setInstallationAccessDraft] = React.useState(null);
  React.useEffect(() => {
    const current = bootstrapQuery.data;
    if (current) {
      setInstallationAccessDraft(draft => current.identity?.authenticated && current.manage &&
        draft?.owner === current.identity.user_ref ? draft : null);
      setAccessSave(result => current.identity?.authenticated &&
        result?.owner === current.identity.user_ref ? result : null);
    }
  }, [bootstrapQuery.data]);
  const consoleValue = React.useMemo(() => ({
    bootstrap: bootstrapQuery.data,
    isLoading: bootstrapQuery.isLoading,
    error: bootstrapQuery.error,
    installationAccessDraft,
    setInstallationAccessDraft,
    accessSave,
    beginAccessSave,
  }), [bootstrapQuery.data, bootstrapQuery.error, bootstrapQuery.isLoading, installationAccessDraft, accessSave, beginAccessSave]);

  // An agent sends the browser to /connect to be allowed. That address has to
  // survive setup and sign-in, or the agent is left waiting for an answer.
  const connecting = location.pathname === "/connect";

  if (accountInvitation) {
    return (
      <div className="relative min-h-dvh bg-background text-foreground">
        <AccountInvite hash={location.hash} onDone={(account) => {
          queryClient.clear();
          openAccount(account, "/welcome");
        }} />
      </div>
    );
  }

  // An invite link is for someone with no account yet, and a password link
  // for someone who cannot sign in. Either takes the whole screen, whoever
  // this browser is or is not signed in as.
  if (location.pathname === "/invite" || location.pathname === "/reset") {
    return (
      <div className="relative min-h-dvh bg-background text-foreground">
        <Invite
          search={location.search}
          passwordLink={location.pathname === "/reset"}
          onDone={() => {
            queryClient.clear();
            navigate("/user/agent", { replace: true });
            void bootstrapQuery.refetch();
          }}
        />
      </div>
    );
  }

  // A new server has no admin yet. Nothing else in the console can work until
  // one exists, so setup takes the whole screen whatever the address was.
  if (setupState(bootstrapQuery.data).needsAdmin) {
    return (
      <div className="relative min-h-dvh bg-background text-foreground">
        <Setup
          search={location.search}
          accountDirectory={bootstrapQuery.data?.account_directory}
          onDone={() => {
            // The account exists and this browser holds its session. Drop the
            // one-time token from the address and start again as that admin.
            queryClient.clear();
            if (!connecting) {
              navigate(bootstrapQuery.data?.account_directory ? "/setup/continue" : "/user/agent", { replace: true });
            } else {
              const target = new URL(window.location.href);
              target.searchParams.delete("token");
              navigate(target, { replace: true });
            }
            void bootstrapQuery.refetch();
          }}
        />
      </div>
    );
  }

  if (connecting && !bootstrapQuery.isLoading) {
    return (
      <div className="relative min-h-dvh bg-background text-foreground">
        <ConnectApprove
          request={new URLSearchParams(location.search).get("request") || ""}
          session={signInState(bootstrapQuery.data)}
          onSignedIn={() => {
            queryClient.clear();
            void bootstrapQuery.refetch();
          }}
        />
      </div>
    );
  }

  // With an admin in place the next step is the database. Only the admin can
  // take it, so anyone else, signed in or not, gets the ordinary console.
  const signedInAdmin = Boolean(bootstrapQuery.data?.identity?.authenticated) &&
    (Boolean(bootstrapQuery.data?.manage) || bootstrapQuery.data?.identity?.role === "admin");
  if (!bootstrapQuery.data?.account_directory && setupState(bootstrapQuery.data).needsDatabase && signedInAdmin && !skippedDatabase) {
    return (
      <div className="relative min-h-dvh bg-background text-foreground">
        <SetupDatabase
          step="Step 2 of 3"
          revision={bootstrapQuery.data?.setup?.config_revision}
          sampleData={setupState(bootstrapQuery.data).sampleData}
          firstConnection
          onDone={() => {
            queryClient.clear();
            navigate("/user/agent", { replace: true });
            void bootstrapQuery.refetch();
          }}
          onSkip={() => {
            rememberSkip(SKIP_DATABASE_KEY);
            setSkippedDatabase(true);
          }}
        />
      </div>
    );
  }

  // Last, a model for the built-in agent.
  if (!bootstrapQuery.data?.account_directory && setupState(bootstrapQuery.data).needsModel && signedInAdmin && !skippedModel) {
    return (
      <div className="relative min-h-dvh bg-background text-foreground">
        <SetupModel
          step="Step 3 of 3"
          revision={bootstrapQuery.data?.setup?.config_revision}
          onDone={() => {
            queryClient.clear();
            navigate("/user/agent", { replace: true });
            void bootstrapQuery.refetch();
          }}
          onSkip={() => {
            rememberSkip(SKIP_MODEL_KEY);
            setSkippedModel(true);
          }}
        />
      </div>
    );
  }

  return (
    <ConsoleProvider value={consoleValue}>
      <RailSlotProvider>
      <div className="relative min-h-dvh bg-background text-foreground">
        <a href="#main-content" className="sr-only z-[100] rounded-md bg-foreground px-4 py-2 font-semibold text-background focus:not-sr-only focus:fixed focus:left-3 focus:top-3">
          Skip to content
        </a>
        <div className="relative mx-auto flex min-h-dvh w-full max-w-[100rem] flex-col md:flex-row">
          <Header />
          <main
            id="main-content"
            data-layout={route.layout}
            data-tone={route.tone}
            className={cn(
              "relative min-w-0 flex-1",
              route.layout === "canvas" ? "min-h-0 overflow-hidden pb-(--chrome-bottom)" : "ui-page"
            )}
          >
            {bootstrapQuery.data?.accountUnavailable && location.pathname !== "/user/inbox"
              && !location.pathname.startsWith("/access/")
              && !(["/admin/setup", "/setup/continue"].includes(location.pathname) && bootstrapQuery.data?.manage)
              ? <div className="grid gap-3 p-3 text-sm"><p role="status">{bootstrapQuery.data.directory?.accounts?.length
                  ? "This account is no longer available. Choose an account to continue."
                  : "You’re signed in. Ask an account admin to send you an account invitation."}</p>
                  {bootstrapQuery.data.directory?.user_id && <CopyButton label="Copy my user ID" text={bootstrapQuery.data.directory.user_id} />}
                  {bootstrapQuery.data.manage && <Link to="/admin/setup" className="underline">Installation setup</Link>}
                </div>
              : (bootstrapQuery.isLoading && !bootstrapQuery.data) || (bootstrapQuery.error && preferredAccount())
                ? <p role="status" className="p-3 text-sm">{bootstrapQuery.error ? "Couldn’t check account access." : "Checking account access…"}</p>
                : children}
          </main>
        </div>
      </div>
      </RailSlotProvider>
    </ConsoleProvider>
  );
};

export default Layout;
