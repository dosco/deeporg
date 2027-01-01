import AccessReadCheck from "./AccessReadCheck";
import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Link } from "@/app/router";
import { fetchJSON } from "@/services/graphql";
import AccessGrants from "./AccessGrants";
import { setWatchEnabled } from "@/services/mission";

const explanations = {
  source_read_only: "Your access to this source allows reads.",
  row_delete_permitted: "The current row policy permits deletion.",
  row_update_permitted: "The current row policy permits updates to the listed fields.",
  row_write_restricted: "The table or row policy does not allow this action on this record.",
  no_visible_editable_fields: "The check could not establish any visible fields you can change.",
  row_check_unsupported: "Access checks for this table need a different record selector.",
};

export default function MyAccess({ account, revision, onAsk, expanded: initiallyExpanded = false }) {
  const [expanded, setExpanded] = React.useState(initiallyExpanded);
  return <section className="grid gap-2 text-sm">
    <Button size="sm" variant="outline" className="justify-self-start"
      aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>My access</Button>
    {expanded && <AccessDetails account={account} revision={revision} onAsk={onAsk} />}
  </section>;
}

function AccessDetails({ account, revision, onAsk }) {
  const url = "/api/v1/accounts/" + account.id + "/access";
  const client = useQueryClient();
  const [record, setRecord] = React.useState(null);
  const queryKey = ["my-access", account.id, account.membership_id, revision];
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => fetchJSON(url + "/me", { signal }),
    refetchOnMount: "always", gcTime: 0, retry: false,
  });
  const pause = useMutation({
    mutationFn: async (work) => {
      const result = await setWatchEnabled(work.id, false, account.id);
      if (result?.enabled !== false) throw new Error("Could not confirm that the work was paused.");
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey });
      void client.invalidateQueries({ queryKey: ["access-grants"] });
      void client.invalidateQueries({ queryKey: ["mission", "watches"] });
    },
  });
  if (query.isLoading) return <p role="status">Loading your access…</p>;
  if (query.error) return <p role="alert">{query.error.message}</p>;
  const info = query.data;
  if (!info) return null;
  return <div className="access-soft-surface grid gap-3">
    <p>{info.account_role === "admin" ? "Account admin" : "Account member"} · {info.profile || "No access profile"}{info.membership_id && " · Membership " + info.membership_id}</p>
    <div className="flex flex-wrap gap-3">
      <Link to="/user/agent?permissions=mine" onClick={onAsk} className="underline">Ask about my access</Link>
      <Link to="/user/agent?permissions=job" onClick={onAsk} className="underline">Check what a job needs</Link>
    </div>
    <div>
      <h3 className="font-semibold">Data sources</h3>
      {info.sources.length ? <ul>{info.sources.map((source) => (
        <li key={source.name}>{source.name} · {source.write_eligible ? "Read, with changes limited by table and row rules" : "Read only"}</li>
      ))}</ul> : <p>{info.data_role_unavailable ? "Your profile uses verified identity roles. Access to the assigned sources could not be confirmed." : "No sources assigned."}</p>}
      {!!info.sources.length && <p className="text-muted-foreground">Table, field and row rules determine what you can see and change.</p>}
    </div>
    {!!info.teams.length && <div>
      <h3 className="font-semibold">Team responsibilities</h3>
      <ul>{info.teams.map((team, index) => (
        <li key={index}>{team.name} · {[team.review && "Reviewer", team.publish && "Publisher"].filter(Boolean).join(", ") || "Member"}</li>
      ))}</ul>
    </div>}
    {!!info.temporary_work?.length && <div>
      <h3 className="font-semibold">Time-limited work</h3>
      <ul className="grid gap-2">{info.temporary_work.map((work) => (
        <li key={work.id} className="flex flex-wrap items-center gap-2">
          <span>{work.name} · {work.active && !(pause.isSuccess && pause.variables?.id === work.id) ? "Active" : "Inactive"} · Ends {new Date(work.expires_at).toLocaleString()}</span>
          {info.can_pause_work && work.active && !(pause.isSuccess && pause.variables?.id === work.id) &&
            <Button variant="outline" size="sm" disabled={pause.isPending} aria-label={"Pause " + work.name}
              onClick={() => pause.mutate(work)}>Pause</Button>}
        </li>
      ))}</ul>
      {pause.error && <p role="alert">{pause.error.message}</p>}
      {pause.isSuccess && <p role="status">{pause.variables.name} paused.</p>}
      <Link to="/user/watches" className="underline">{info.more_temporary_work ? "See all in Watches" : "Manage in Watches"}</Link>
    </div>}
    <AccessGrants record={record} onStart={setRecord} url={url + "/grants"} sources={info.sources}
      clocks={info.can_pause_work ? info.temporary_work?.filter((work) => work.clock && work.active) : []} />
    {!!info.sources.length && <AccessReadCheck key={revision} account={account.id} sources={info.sources} />}
    {!!info.sources.length && <RecordAccess onDelegate={setRecord} url={url} sources={info.sources} />}
  </div>;
}

function RecordAccess({ url, sources, onDelegate }) {
  const [draft, setDraft] = React.useState({ database: sources[0].name, table: "", id: "", action: "update" });
  const check = useMutation({
    mutationFn: (request) => fetchJSON(url + "/explain", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request),
    }),
  });
  function edit(field) {
    return (event) => {
      setDraft({ ...draft, [field]: event.target.value });
      check.reset();
    };
  }
  return <form className="grid gap-2 border-t pt-3" onSubmit={(event) => {
    event.preventDefault();
    check.mutate(draft);
  }}>
    <h3 className="font-semibold">Check access to a record</h3>
    <label className="grid gap-1">Source
      <Select value={draft.database} onChange={edit("database")}>
        {sources.map((source) => <option key={source.name}>{source.name}</option>)}
      </Select>
    </label>
    <label className="grid gap-1">Table
      <Input value={draft.table} onChange={edit("table")} maxLength={256} required />
    </label>
    <label className="grid gap-1">Record ID
      <Input value={draft.id} onChange={edit("id")} maxLength={256} required />
    </label>
    <label className="grid gap-1">Action
      <Select value={draft.action} onChange={edit("action")}>
        <option value="update">Update</option>
        <option value="delete">Delete</option>
      </Select>
    </label>
    <Button size="sm" type="submit" className="justify-self-start" disabled={check.isPending}>Check access</Button>
    {check.error && <p role="alert">{check.error.message}</p>}
    {check.data && <div role="status">
      {check.data.reasons.map((reason) => <p key={reason}>{explanations[reason] || "The check could not confirm access."}</p>)}
      {!!check.data.fields?.length && <p>Editable fields · {check.data.fields.join(", ")}</p>}
      {!!check.data.fields?.length && <Button variant="outline" type="button" size="sm" onClick={() => onDelegate({
        source: draft.database, table: draft.table, record: draft.id, fields: check.data.fields.length === 1 ? check.data.fields[0] : "",
        name: "Check " + draft.table + " " + draft.id, request: crypto.randomUUID(),
      })}>Delegate a check on this record</Button>}
      {check.data.revision_required && <p>Updating this record requires its current revision.</p>}
    </div>}
  </form>;
}
