import React from "react";
import { Link, useLocation, useNavigate } from "@/app/router";
import { workspaceDefinitions, managementAccounts } from "@/app/workspaces";
import { PageHeader, LoadingState } from "@/components/ui";
import { Select } from "@/components/ui/select";
import { Button } from "@/components/ui/button";
import { useConsole } from "@/components/Layout/console-context";
import { openAccount } from "@/services/accounts";
import AccountAccess from "@/components/Layout/AccountAccess";
import MyAccess from "@/components/Layout/MyAccess";

export default function PeopleAccess() {
  const { bootstrap, isLoading, accessSave, beginAccessSave } = useConsole();
  const { pathname, search } = useLocation();
  const navigate = useNavigate();
  const [dirty, setDirty] = React.useState(false);
  const params = new URLSearchParams(search);
  if (isLoading) return <LoadingState />;
  const accounts = managementAccounts(bootstrap);
  const target = params.has("manage") ? params.get("manage") : accounts.find(item => item.id === bootstrap?.account?.id)?.id ||
    (accounts.length === 1 ? accounts[0].id : "");
  const account = accounts.find(item => item.id === target);
  const member = bootstrap?.directory?.accounts?.find(item => item.id === target);
  const active = member?.id === bootstrap?.account?.id;
  const scope = JSON.stringify([bootstrap?.identity?.user_ref, bootstrap?.account?.membership_id,
    account?.id, member?.membership_id, member?.role, !!bootstrap?.manage]);
  const canAsk = Boolean(active && member?.membership_id && bootstrap?.scope?.environment === "agentic" && !bootstrap?.setup?.needs_model);
  const section = pathname.split("/")[2] || "overview";
  const targetQuery = account ? "?manage=" + account.id : "";
  const canLeave = () => !dirty || window.confirm("Discard your unsaved account access changes?");
  return <div className="access-workspace ui-stack max-w-5xl">
    <header className="access-workspace-header">
      <div className="min-w-0">
        <h1 className="access-workspace-title">People &amp; access</h1>
        <p className="access-workspace-context break-words">{account ? account.name + (member ? "" : " · Managing only") : "Choose an account to manage."}</p>
      </div>
    {accounts.length > 1 && <label className="access-account-control grid max-w-sm gap-1.5 text-xs text-muted-foreground">Managing account
      <Select value={account?.id || ""} onChange={event => {
        if (canLeave()) {
          setDirty(false);
          navigate(pathname + "?manage=" + event.target.value);
        }
      }}>
        {!account && <option value="" disabled>Choose an account</option>}
        {accounts.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </Select>
    </label>}
    </header>
    {!account ? <p role="status">{target || !accounts.length ? "Account access administration is unavailable." : "Choose an account above."}</p> : <>
      <nav className="access-section-nav hidden text-sm md:flex" aria-label="People and access sections">
        {workspaceDefinitions.access.items.map(item => <Link key={item.path} className="aria-[current=page]:font-semibold"
          aria-current={pathname === item.path ? "page" : undefined} to={item.path + targetQuery}>{item.label}</Link>)}
      </nav>
      {member && !active && <Button className="justify-self-start" variant="outline" onClick={() => {
        if (canLeave()) openAccount(account.id, pathname + targetQuery);
      }}>Switch to this account</Button>}
      {section === "overview" && <section className="access-soft-surface grid gap-3" aria-labelledby="access-overview-title">
        <h2 id="access-overview-title" className="access-section-title">Manage your account</h2>
        <div className="flex flex-wrap gap-4 text-sm">
          {bootstrap?.manage && <Link className="underline" to="/setup/continue">Finish setup</Link>}
          <Link className="underline" to={"/access/invitations" + targetQuery}>Invite a teammate</Link>
          <Link className="underline" to={"/access/teams" + targetQuery}>Create a team</Link>
          <Link className="underline" to={"/access/sources" + targetQuery}>Review source access</Link>
        </div>
      </section>}
      <AccountAccess key={scope}
        account={account.id} accountName={account.name} canAsk={canAsk} section={section} onDirty={setDirty}
        savedRevision={accessSave?.scope === scope ? accessSave.revision : undefined}
        onBeginSave={beginAccessSave ? () => beginAccessSave(scope, bootstrap?.identity?.user_ref) : undefined}
        inspectedMember={params.get("member")} suggestedName={params.get("name")} inviteTeam={params.get("team")} inviteProfile={params.get("profile")} />
    </>}
  </div>;
}

export function PersonalAccess({ welcome }) {
  const { bootstrap, isLoading } = useConsole();
  const account = bootstrap?.account;
  if (isLoading) return <LoadingState />;
  if (!account) return <p role="alert">This membership is unavailable. Choose an account or contact your admin.</p>;
  return <div className="access-workspace ui-stack max-w-2xl">
    <PageHeader title={welcome ? "You joined " + account.name : "My access"} description={welcome ? undefined : account.name} />
    <MyAccess account={account} revision={bootstrap.scope?.access_revision} expanded />
    <div className="flex flex-wrap gap-4 text-sm">
      <Link className="underline" to="/user/inbox">Open Inbox</Link>
      <Link className="underline" to="/user/agent">Open DeepORG</Link>
    </div>
  </div>;
}
