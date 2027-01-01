import React from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { useBlueprintAction } from "./BlueprintFiles";

const labels = {
  update: "Update from a file", shared_update: "Update from shared release", sync: "Compare with original", customize: "Change suggested maximum",
  fork: "Create private fork", rollback: "Roll back definition", retire: "Retire Blueprint", restore: "Restore Blueprint",
};
const grid = "grid min-w-0 gap-3 [overflow-wrap:anywhere]";

export default function BlueprintReleases({ draft, update, sharedUpdate }) {
  const { blueprint, parent, forked_from, imported, retired, history, digest } = draft;
  const name = blueprint.name;
  const choices = retired ? ["restore"] : [
    ...(sharedUpdate ? ["shared_update"] : []),
    ...(parent ? ["sync"] : imported && !draft.team_origin && (!draft.origin || update) ? ["update"] : []), "customize", "fork",
    ...(history?.length ? ["rollback"] : []), "retire",
  ];
  const action = useBlueprintAction(name);
  const [operation, setOperation] = React.useState(choices[0]);
  const [fork, setFork] = React.useState("");
  const [maximum, setMaximum] = React.useState(String(draft.maximum));
  const [revision, setRevision] = React.useState(history?.length);
  const [file, setFile] = React.useState("");
  const [error, setError] = React.useState("");
  const [reading, setReading] = React.useState(false);
  const result = action.data;
  const choosing = result?.conflict && !result.review;
  function edit(set, value) {
    action.reset();
    setError("");
    set(value);
  }
  async function read(input) {
    const selected = input.files?.[0];
    edit(setFile, "");
    if (!selected) return;
    if (selected.size > 8192) return setError("Choose a Blueprint JSON file up to 8 KB.");
    setReading(true);
    try { setFile(await selected.text()); }
    catch { setError("Could not read this file."); }
    finally { setReading(false); }
  }
  const target = operation === "customize" || operation === "fork";
  function compare(resolution) {
    const change = { operation, resolution };
    if (operation === "fork") change.fork = fork;
    if (operation === "rollback") change.revision = revision;
    action.mutate({ action: "compare", name, change,
      ...(operation === "shared_update" && { expected: sharedUpdate.version }),
      ...(target && { maximum: Number(maximum) }), ...(operation === "update" && (update ? { expected: update.origin.id } : { file })) });
  }
  return <details className="min-w-0 rounded-lg border border-border p-3">
    <summary className="cursor-pointer font-medium">{retired ? "Restore retired Blueprint" : "Manage releases"}</summary>
    <div className={grid + " mt-3"}>
      <p>Current release · {digest.slice(0, 12)} · Maximum {draft.maximum}</p>
      {parent && <p>Forked from {parent} · {forked_from.slice(0, 12)}. This copy stays private.</p>}
      {!!history?.length && <details>
        <summary className="cursor-pointer">Earlier definitions ({history.length})</summary>
        <ol>{history.map((v, i) => <li key={i} className="mt-2">
          {i + 1}. {v.digest.slice(0, 12)} · Maximum {v.maximum} · Replaced {new Date(v.replaced).toLocaleString()} ({v.change}){v.origin && " · " + v.origin.publisher + " release " + v.origin.version}
        </li>)}</ol>
      </details>}
      <form onSubmit={e => {
        e.preventDefault();
        if (choosing || (operation === "update" && !update && !file)) return;
        if (result?.review) action.mutate({ ...action.variables, action: "apply", review: result.review });
        else compare();
      }}>
        <fieldset className={grid} disabled={action.isPending || reading}>
          <label>Release action
            <Select value={operation} onChange={e => { edit(setOperation, e.target.value); setFile(""); }}>
              {choices.map(k => <option key={k} value={k}>{k === "update" && update ? "Update from Exchange" : labels[k]}</option>)}
            </Select>
          </label>
          {operation === "update" && update && <p>Verified publisher · {update.origin.publisher} · Release {update.origin.version} · Maximum {update.maximum}</p>}
          {operation === "shared_update" && <p>{sharedUpdate.team_name} · New suggested maximum {sharedUpdate.maximum}</p>}
          {operation === "update" && !update && <label>Updated Blueprint JSON
            <Input type="file" accept=".json,application/json" onChange={e => read(e.target)} />
            <span className="text-sm">Publisher unverified. Choose a file with the same name and report method.</span>
          </label>}
          {operation === "fork" && <label>Private fork name
            <Input required maxLength={48} placeholder="regional-check" value={fork} onChange={e => edit(setFork, e.target.value)} />
          </label>}
          {target && <label>Suggested maximum
            <Input required type="number" min="0" max="1000000000" step="1" value={maximum} onChange={e => edit(setMaximum, e.target.value)} />
          </label>}
          {operation === "rollback" && <label>Earlier definition
            <Select value={String(revision)} onChange={e => edit(setRevision, Number(e.target.value))}>
              {history.map((v, i) => <option key={i} value={i + 1}>{i + 1}. Maximum {v.maximum} · {v.digest.slice(0, 12)}</option>)}
            </Select>
          </label>}
          {(error || action.error) && <p role="alert">{error || action.error.message}</p>}
          {result?.applied ? <p role="status">Saved {result.name} in your private catalog.</p> : <>
            {result && <div className={grid + " rounded-lg bg-muted p-3"} role="status">
              {result.base != null && <p>The source maximum was {result.base}. Your local maximum is {result.current}. The new source suggests {result.incoming}.</p>}
              {choosing ? <>
                <Button type="button" variant="outline" onClick={() => compare("local")}>Keep local maximum</Button>
                <Button type="button" variant="outline" onClick={() => compare("incoming")}>Use incoming maximum</Button>
              </> : <>
                <strong>{result.name} · {result.digest.slice(0, 12)}</strong>
                {operation === "retire" ? <p>Stops new checks and reruns. The definition and tasks stay available for recovery.</p> :
                  operation === "restore" ? <p>Allows checks again under current permissions. Nothing runs automatically.</p> :
                  <p>Maximum {result.current} → {result.proposed}. Existing tasks keep their reviewed release and inputs.</p>}
                <p>All three synthetic checks passed. The {blueprint.role.id} role, {blueprint.role.skill} skill, {blueprint.metric.id} count and private chat destination are unchanged.</p>
                <p>This changes only the private catalog. It grants no access, moves no approvals and cannot reverse business actions.</p>
                {result.conflict && <Button type="button" variant="outline" onClick={() => compare()}>Reconsider maximum</Button>}
              </>}
            </div>}
            {!choosing && <Button size="sm" className="justify-self-start" type="submit" disabled={operation === "update" && !update && !file}>
              {result?.review ? "Confirm change" : "Compare releases"}
            </Button>}
          </>}
        </fieldset>
      </form>
    </div>
  </details>;
}
