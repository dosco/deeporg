import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Link, useLocation, useNavigate } from "@/app/router";
import { PageHeader, LoadingState } from "@/components/ui";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { useConsole } from "@/components/Layout/console-context";
import AccessReadCheck from "@/components/Layout/AccessReadCheck";
import { fetchJSON } from "@/services/graphql";
import SetupDatabase from "./SetupDatabase";
import SetupModel from "./SetupModel";

const steps = [
  ["database", "Connect data"], ["access", "Choose initial access"], ["model", "Choose a model"],
  ["verify", "Verify access"], ["team", "Bring in your team"],
];

export default function Onboarding() {
  const { bootstrap, isLoading } = useConsole();
  const { search } = useLocation();
  const navigate = useNavigate();
  const client = useQueryClient();
  const { account, manage, setup } = bootstrap || {};
  const policy = useQuery({
    queryKey: ["account-access", account?.id],
    queryFn: ({ signal }) => fetchJSON("/api/v1/accounts/" + account.id + "/account-access", { signal }),
    enabled: Boolean(account && manage),
    retry: false,
  });
  const granted = useQuery({
    queryKey: ["onboarding-my-access", account?.id, account?.membership_id, bootstrap?.scope?.access_revision],
    queryFn: ({ signal }) => fetchJSON("/api/v1/accounts/" + account.id + "/access/me", { signal }),
    enabled: Boolean(account && manage),
    retry: false,
  });
  const step = steps.find(([id]) => id === new URLSearchParams(search).get("step"))?.[0] ||
    (setup?.needs_database ? "database" : !granted.data?.sources?.length && account ? "access" : setup?.needs_model ? "model" : "verify");
  if (isLoading) return <LoadingState />;
  if (!manage) return <p role="alert">Installation setup requires an installation administrator.</p>;

  const go = next => navigate("/setup/continue?step=" + next);
  function done(next) {
    void client.invalidateQueries({ queryKey: ["console-bootstrap"] });
    void client.invalidateQueries({ queryKey: ["account-access", account?.id] });
    void client.invalidateQueries({ queryKey: ["onboarding-my-access"] });
    go(next);
  }
  const manageQuery = account ? "?manage=" + account.id : "";
  const sources = (policy.data?.sources || []).filter(item => !item.retired);
  return <div className="access-workspace access-setup ui-stack max-w-3xl">
    <PageHeader title="Finish setup" description={account?.name} />
    <nav aria-label="Setup steps" className="access-section-nav flex text-sm">
      {steps.map(([id, label]) => <Link key={id} className="aria-[current=step]:font-semibold aria-[current=step]:border-b-foreground" aria-current={step === id ? "step" : undefined}
        to={"/setup/continue?step=" + id}>{label}</Link>)}
    </nav>
    <dl className="access-soft-surface flex flex-wrap gap-x-8 gap-y-3 text-sm [&_dt]:mb-1 [&_dt]:text-xs [&_dt]:text-muted-foreground [&_dd]:font-medium">
      <div><dt>Connection</dt><dd>{setup?.needs_database ? "No database connected" : "Database connected"}</dd></div>
      {account && <div><dt>Your data access</dt><dd>{granted.isLoading ? "Checking…" : granted.error ? "Unavailable" :
        granted.data?.sources?.length ? "Source assigned" : "No source assigned"}</dd></div>}
      <div><dt>Model</dt><dd>{setup?.needs_model ? "No model selected" : "Model configured"}</dd></div>
    </dl>
    {step === "database" && <SetupDatabase embedded revision={setup?.config_revision} sampleData={setup?.sample_data} firstConnection={Boolean(setup?.needs_database)}
      onDone={() => done("access")} onSkip={() => go("access")} />}
    {step === "access" && <section className="access-section grid gap-4" aria-labelledby="initial-access">
      <h2 id="initial-access">Choose initial access</h2>
      {!account ? <p>Choose or create an account from the account menu.</p> :
        policy.isLoading || granted.isLoading ? <LoadingState /> :
          <FirstGrant key={account.id} account={account} policy={policy.data} sources={sources} granted={granted.data}
            onDone={() => done("model")} />}
      <div className="mt-4 flex flex-wrap gap-4 text-sm">
        {account && <Link className="underline" to={"/access/sources" + manageQuery}>Customize access</Link>}
        <Button variant="ghost" onClick={() => go("model")}>Later</Button>
      </div>
    </section>}
    {step === "model" && <SetupModel embedded revision={setup?.config_revision} onDone={() => done("verify")} onSkip={() => go("verify")} />}
    {step === "verify" && <section className="access-section grid gap-4" aria-labelledby="verify-access">
      <h2 id="verify-access">Verify access</h2>
      {account && <AccessReadCheck key={account.id + ":" + (bootstrap.scope?.access_revision || "")}
        account={account.id} sources={granted.data?.sources?.length ? granted.data.sources : sources} />}
      <div className="mt-4 flex flex-wrap gap-4">
        {!setup?.needs_model && <Link className="underline" to="/user/agent">Ask a first question</Link>}
        <Button onClick={() => go("team")} variant="secondary">Continue to your team</Button>
      </div>
    </section>}
    {step === "team" && <section className="access-section grid gap-4" aria-labelledby="team-setup">
      <h2 id="team-setup">Bring in your team</h2>
      <div className="flex flex-wrap gap-4">
        {account && <>
          <Link className="underline" to={"/access/invitations" + manageQuery}>Invite a teammate</Link>
          <Link className="underline" to={"/access/teams" + manageQuery}>Create a team</Link>
        </>}
        <Link className="underline" to={account ? "/access/overview" + manageQuery : "/user/agent"}>Finish</Link>
      </div>
    </section>}
    <Link className="justify-self-start text-sm underline" to="/user/agent">Continue to DeepORG</Link>
  </div>;
}

function FirstGrant({ account, policy, sources, granted, onDone }) {
  const [selected, setSelected] = React.useState("");
  const [roleChoice, setRoleChoice] = React.useState("");
  const source = selected || sources[0]?.name || "";
  const roles = (policy?.roles || []).filter(item => item !== "@identity");
  const role = roleChoice || (source === "sample" && roles.includes("user") ? "user" : roles.length === 1 ? roles[0] : "");
  const url = "/api/v1/accounts/" + account.id + "/account-access";
  const review = useMutation({
    mutationFn: () => fetchJSON(url + "/first-grant", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ source, role }),
    }),
  });
  const save = useMutation({
    mutationFn: () => fetchJSON(url, {
      method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify(review.data.draft),
    }),
    onSuccess: onDone,
    onError: () => review.reset(),
  });
  if (granted?.sources?.length) return <div className="grid gap-3">
    <p>Your membership has a source assigned. You can verify it with a read.</p>
    <Button className="justify-self-start" onClick={onDone}>Continue to model setup</Button>
  </div>;
  if (!sources.length) return <p>Connect a database to choose initial access.</p>;
  if (!roles.length) return <p>Configure an eligible data role in Installation setup.</p>;
  const existing = policy?.policy;
  if (existing && (Object.keys(existing.source_ceiling || {}).length || existing.label_roles?.length ||
      existing.labels?.length || existing.teams?.length || policy.members?.length !== 1 || policy.next_after_user)) {
    return <p>Review this account’s existing policy in People &amp; access.</p>;
  }
  return <div className="access-form mt-3">
    <label className="grid gap-1">Source
      <Select value={source} onChange={event => { setSelected(event.target.value); review.reset(); }}>
        {sources.map(item => <option key={item.name} value={item.name}>{item.name}</option>)}
      </Select>
    </label>
    <label className="grid gap-1">Data role
      <Select value={role} onChange={event => { setRoleChoice(event.target.value); review.reset(); }}>
        <option value="">Choose a role</option>
        {roles.map(item => <option key={item} value={item}>{item}</option>)}
      </Select>
    </label>
    <p>Review the source and role before applying. Existing table, row and column rules determine which records you can read.</p>
    {review.data ? <section aria-label="Review initial access" className="access-soft-surface grid gap-3">
      <p>Allow {account.name} read access to {source} and delegate {role} for use in profiles.</p>
      <p>Create {review.data.draft.labels[0].name} and assign it to your membership. Future members receive no default.</p>
      <div className="flex flex-wrap gap-2">
        <Button disabled={save.isPending} onClick={() => save.mutate()}>Apply read access</Button>
        <Button disabled={save.isPending} variant="ghost" onClick={() => review.reset()}>Cancel</Button>
      </div>
    </section> : <Button className="justify-self-start" disabled={!role || review.isPending} onClick={() => review.mutate()}>Give me read access</Button>}
    {(review.error || save.error) && <p role="alert">{(review.error || save.error).message}</p>}
  </div>;
}
