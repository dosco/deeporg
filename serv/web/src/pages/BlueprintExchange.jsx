import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { fetchJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { BlueprintDetails } from "@/components/BlueprintDecision";
import { blueprintEndpoint } from "./BlueprintFiles";

const url = blueprintEndpoint + "?view=exchange";
const grid = "grid min-w-0 gap-3 [overflow-wrap:anywhere]";
const panel = grid + " rounded-lg border border-border p-3";

export function useExchangeDirectory(enabled) {
  const identity = useOperatorIdentity();
  return useQuery({
    queryKey: ["blueprint-exchange", operatorIdentityKey(identity)],
    queryFn: () => fetchJSON(url, { account: identity.accountId }),
    enabled, retry: false, staleTime: 0,
  });
}

function useExchange() {
  const client = useQueryClient();
  const identity = useOperatorIdentity();
  return useMutation({
    mutationFn: body => fetchJSON(url, { account: identity.accountId, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }),
    onSuccess(result, body) {
      if (!result.applied) return;
      client.invalidateQueries({ queryKey: ["blueprint-exchange"] });
      if (body.action === "adopt") client.invalidateQueries({ queryKey: ["blueprint-library", operatorIdentityKey(identity)] });
    },
  });
}

function Feedback({ action }) {
  if (action.error) return <p role="alert">{action.error.message}</p>;
  if (action.isPending) return <p role="status">Checking release…</p>;
  if (action.data?.applied) return <p role="status">{{
    publish: "Signed and listed. Download the file to share it.", curate: "Catalog updated.", withdraw: "Withdrawn. Share the signed notice with other installations.",
    hide: "Removed from local discovery.", report: "Reported to this installation’s administrators.",
    adopt: "Private copy saved. Choose Try here to connect it to your data.",
  }[action.variables.action]}</p>;
  return null;
}

function download(file) {
  const r = JSON.parse(file);
  const link = document.createElement("a");
  link.href = URL.createObjectURL(new Blob([file], { type: "application/json" }));
  link.download = r.report.blueprint.name + "-v" + r.version + (r.withdrawn ? ".withdrawn" : "") + ".exchange.json";
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

function Review({ action, label, children }) {
  const result = action.data;
  return <>
    <Feedback action={action} />
    {result?.file && action.variables.action !== "download" && <Button type="button" size="sm" onClick={() => download(result.file)}>Download signed file</Button>}
    {result?.review && !result.applied && <div className={grid + " rounded-lg bg-muted p-3"}>
      <strong>{result.release.publisher} · Release {result.release.version}{result.release.withdrawn ? " · Withdrawal notice" : ""}</strong>
      <p>Suggested maximum {result.release.report.maximum}</p>
      <p>{result.release.terms}</p>
      {children}
      {label && <Button type="button" size="sm" className="justify-self-start"
        onClick={() => action.mutate({ ...action.variables, action: action.variables.action === "inspect" ? "adopt" : action.variables.action, review: result.review })}>{label}</Button>}
      <BlueprintDetails label="Release metadata and test cases">
        <p>Publisher public key <code className="break-all">{result.release.public_key}</code></p>
        <pre className="max-h-60 overflow-auto text-xs">{JSON.stringify(result.release, null, 2)}</pre>
      </BlueprintDetails>
    </div>}
  </>;
}

export function ExchangePublication({ name }) {
  const action = useExchange();
  const [publisher, setPublisher] = React.useState("");
  return <details className={panel}>
    <summary className="cursor-pointer font-medium">Publish to Blueprint Exchange</summary>
    <form onSubmit={e => { e.preventDefault(); action.mutate({ action: "publish", name, publisher }); }}>
      <fieldset className={grid + " mt-3"} disabled={action.isPending}>
        <p>Publication lists the report across this installation and permits external distribution. The signed file includes the name and target. Share your public key separately with recipients.</p>
        <label>Publisher name
          <Input required maxLength={48} placeholder="northwind" value={publisher} onChange={e => { action.reset(); setPublisher(e.target.value); }} />
        </label>
        <p className="text-sm">Use the same lowercase name for every release from this installation.</p>
        <Button size="sm" type="submit" variant="outline">Review external publication</Button>
        <Review action={action} label="Authorize distribution and sign">
          <p>Confirm you have permission to share this report under these terms. Other installations can keep copies after withdrawal.</p>
        </Review>
      </fieldset>
    </form>
  </details>;
}

function Curate() {
  const action = useExchange();
  const [publisher, setPublisher] = React.useState("");
  const [key, setKey] = React.useState("");
  const [file, setFile] = React.useState("");
  const [error, setError] = React.useState("");
  const [reading, setReading] = React.useState(false);
  async function read(selected) {
    action.reset();
    setFile("");
    setError("");
    if (!selected) return;
    if (selected.size > 8192) return setError("Choose a signed file up to 8 KB.");
    setReading(true);
    try { setFile(await selected.text()); }
    catch { setError("Could not read this file."); }
    finally { setReading(false); }
  }
  return <details className={panel}>
    <summary className="cursor-pointer font-medium">Curate a release or withdrawal</summary>
    <form onSubmit={e => { e.preventDefault(); action.mutate({ action: "curate", publisher, public_key: key, file }); }}>
      <fieldset className={grid + " mt-3"} disabled={reading || action.isPending}>
        <p>Confirm the name and public key with the publisher through a trusted channel separate from the file. A signature alone cannot tell you who owns a key.</p>
        <label>Expected publisher<Input required value={publisher} maxLength={48} onChange={e => { action.reset(); setPublisher(e.target.value); }} /></label>
        <label>Verified public key<Input required value={key} pattern="[a-f0-9]{64}" onChange={e => { action.reset(); setKey(e.target.value.trim()); }} /></label>
        <label>Signed Exchange JSON<Input type="file" accept=".json,application/json" onChange={e => read(e.target.files?.[0])} /></label>
        {error && <p role="alert">{error}</p>}
        <Button size="sm" type="submit" variant="outline" disabled={!file}>Check signature and examples</Button>
        <Review action={action} label={action.data?.release?.withdrawn ? "Apply withdrawal notice" : "List for this installation"}>
          <p>Owners must review and adopt each release separately. Existing tasks will keep their original settings.</p>
        </Review>
      </fieldset>
    </form>
  </details>;
}

function Listing({ item, admin, draft, canSave }) {
  const action = useExchange();
  const [reason, setReason] = React.useState("misleading");
  const { publisher, version, id, digest } = item.origin;
  const send = (op, extra) => action.mutate({ action: op, id, ...extra });
  const op = action.variables?.action;
  const status = item.withdrawn ? "Withdrawn" : item.hidden ? "Removed locally" : item.available ? "Available" : "Earlier release";
  const label = { inspect: !draft && canSave ? "Save private copy" : "", hide: "Confirm local removal", withdraw: "Sign withdrawal notice" }[op];
  return <article aria-label={item.name + " release " + version} className={panel}>
    <strong>{item.name} · Release {version}</strong>
    <p>{publisher} · {status} · {item.metric.replaceAll("-", " ")} · Maximum {item.maximum}</p>
    <p className="text-xs text-muted-foreground">Source digest · {digest.slice(0, 12)}</p>
    {draft && item.available && <p>{item.installed && !draft.parent ? item.installed < version
      ? "An update is available. Open Manage releases on your private copy to compare it."
      : "You already have this release." : "A private report already uses this name."}</p>}
    {(item.withdrawn || item.hidden) && <p>Review any local copies and saved tasks. They remain in place until their owners retire them.</p>}
    {admin && <details>
      <summary className="cursor-pointer">Local audit and reports</summary>
      <p>Listed {new Date(item.listed_at).toLocaleString()}{item.removed_at && " · Removed " + new Date(item.removed_at).toLocaleString()}</p>
      <p>Reports · {item.reports?.join(", ") || "None"}</p>
      <p>Public key <code className="break-all">{item.origin.public_key}</code></p>
      <p>Source digest <code className="break-all">{digest}</code></p>
    </details>}
    <fieldset disabled={action.isPending} className={grid}>
      {item.available && <Button size="sm" variant="outline" onClick={() => send("inspect")}>Inspect verified release</Button>}
      <Review action={action} label={label}>
        {op === "inspect" && <p>The signature matches the key checked by your installation. Saving creates no tasks, schedules or permissions.</p>}
        {(op === "hide" || op === "withdraw") && <p>This stops new discovery. Local copies and pending work are unaffected.</p>}
      </Review>
      {admin && <div className="flex flex-wrap gap-2">
        {(!item.hidden || item.withdrawn) && <Button size="sm" variant="outline" onClick={() => action.mutate({ action: "download", id }, { onSuccess: r => download(r.file) })}>Download signed {item.withdrawn ? "notice" : "release"}</Button>}
        {!item.hidden && !item.withdrawn && <Button size="sm" variant="outline" onClick={() => send("hide")}>Remove locally</Button>}
        {item.published_here && !item.withdrawn && <Button size="sm" variant="outline" onClick={() => send("withdraw")}>Withdraw release</Button>}
      </div>}
      {canSave && item.available && <details>
        <summary className="cursor-pointer">Report a problem</summary>
        <label>Reason<Select value={reason} onChange={e => setReason(e.target.value)}>
          <option value="misleading">Misleading description</option>
          <option value="identity">Publisher identity</option>
          <option value="unsafe">Unsafe behavior</option>
          <option value="terms">Redistribution rights</option>
        </Select></label>
        <p>Only the category is recorded locally for installation administrators.</p>
        <Button size="sm" variant="outline" onClick={() => send("report", { reason })}>Report locally</Button>
      </details>}
    </fieldset>
  </article>;
}

export function BlueprintExchange({ directory, drafts, canSave }) {
  const [query, setQuery] = React.useState("");
  const { admin, items } = directory;
  const matches = (items || []).filter(x => [x.name, x.origin.publisher, x.metric].join(" ").toLowerCase().includes(query.trim().toLowerCase()));
  return <details className={panel}>
    <summary className="cursor-pointer font-medium">Blueprint Exchange</summary>
    <div className={grid + " mt-3"}>
      <p>Browse reports approved for this installation. Each owner reviews a private copy and connects it to local data.</p>
      {admin && <Curate />}
      {!!items?.length && <label>Search the Exchange<Input value={query} onChange={e => setQuery(e.target.value)} /></label>}
      {!matches.length && <p>{items?.length ? "No matching releases." : "There are no curated releases here yet."}</p>}
      {matches.map(item => <Listing key={item.origin.id} item={item} admin={admin} canSave={canSave}
        draft={drafts.find(d => d.blueprint.name === item.name)} />)}
    </div>
  </details>;
}
