import React, { useState } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { DataErrorState, LoadingState, PageHeader, Panel } from "@/components/ui";
import { useQuery } from "@/lib/query";
import { errorText } from "@/services/graphql";
import { saveSetupGoals, setupGoals } from "@/services/session";

export default function SetupGoals({ databases, onClose, onSaved }) {
  const query = useQuery({ queryKey: ["setup-goals"], queryFn: setupGoals, staleTime: 0 });
  return <div className="ui-stack max-w-3xl">
    <Button variant="ghost" className="self-start" onClick={onClose}>Back to Setup</Button>
    <PageHeader title="Goal planning" description="Actions change one existing row. People review the steps before any changes are applied." />
    {query.isLoading && <LoadingState />}
    {query.error && <DataErrorState error={query.error} />}
    {query.data && <GoalRules key={query.data.version} initial={query.data} databases={databases}
      reload={query.refetch} onSaved={onSaved} />}
  </div>;
}

const labels = { name: "Action name", description: "Description", table: "Table", schema: "Schema (optional)",
  column: "State column", initial: "Initial state", from: "From state", to: "To state" };

function GoalField({ row, name, change, required = true }) {
  return <label className="grid gap-1 text-sm">
    {labels[name]}
    <Input value={row[name] ?? ""} onChange={event => change(name, event.target.value)} required={required} />
  </label>;
}

function CostField({ row, change }) {
  return <label className="grid gap-1 text-sm">
    Cost
    <Input type="number" min="0" step="1" placeholder="1" value={row.cost ?? ""}
      onChange={event => change("cost", event.target.value === "" ? undefined : event.target.valueAsNumber)} />
  </label>;
}

function GoalTable({ row, change, databases }) {
  return <div className="grid gap-3 sm:grid-cols-3">
    <label className="grid gap-1 text-sm">Source
      <Select value={row.source} required onChange={event => change("source", event.target.value)}>
        {databases.map(db => <option key={db.name} value={db.name}>{db.name}</option>)}
      </Select>
    </label>
    <GoalField row={row} name="schema" required={false} change={change} />
    <GoalField row={row} name="table" change={change} />
  </div>;
}

function replaceAt(rows, index, row) {
  return rows.map((item, i) => i === index ? row : item);
}

function GoalRules({ initial, databases, reload, onSaved }) {
  const [actions, setActions] = useState(initial.actions ?? []);
  const [machines, setMachines] = useState(initial.state_machines ?? []);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState(null);
  const target = { source: databases[0]?.name ?? "", table: "" };
  const transition = { name: "", from: "", to: "" };

  async function save(event) {
    event.preventDefault();
    setError(null);
    setPending(true);
    try {
      await saveSetupGoals({ version: initial.version, actions, state_machines: machines });
      onSaved();
    } catch (err) {
      setError(err);
    } finally {
      setPending(false);
    }
  }

  return <form className="ui-stack" onSubmit={save}>
    <fieldset disabled={pending} className="ui-stack">
      <Panel title="Actions">
        <div className="space-y-4">
          {actions.map((row, index) => {
            const change = (key, value) => setActions(replaceAt(actions, index, { ...row, [key]: value }));
            return <fieldset key={index} className="grid gap-3 rounded-md border p-3">
              <legend className="px-1 text-sm font-medium">{row.name || "New action"}</legend>
              <GoalTable row={row} change={change} databases={databases} />
              <div className="grid gap-3 sm:grid-cols-2">
                <GoalField row={row} name="name" change={change} />
                <CostField row={row} change={change} />
              </div>
              <GoalField row={row} name="description" change={change} required={false} />
              <div className="grid gap-3 sm:grid-cols-2">
                <label className="grid gap-1 text-sm">Required values
                  <Textarea value={row.require} className="font-mono" rows={2} required
                    placeholder={'{"status":"open"}'} onChange={event => change("require", event.target.value)} />
                </label>
                <label className="grid gap-1 text-sm">New values
                  <Textarea value={row.set} className="font-mono" rows={2} required
                    placeholder={'{"severity":"urgent"}'} onChange={event => change("set", event.target.value)} />
                </label>
              </div>
              <Button type="button" variant="ghost" className="justify-self-start" onClick={() => setActions(actions.filter((_, i) => i !== index))}>Remove action</Button>
            </fieldset>;
          })}
          <Button type="button" variant="secondary" onClick={() => setActions([...actions, { ...target, name: "", require: "", set: "" }])}>Add action</Button>
        </div>
      </Panel>
      <Panel title="State machines">
        <p className="mb-3 text-sm text-muted-foreground">GraphJin requires registered transitions when changing a protected column.</p>
        <div className="space-y-4">
          {machines.map((row, index) => {
            const change = (key, value) => setMachines(replaceAt(machines, index, { ...row, [key]: value }));
            return <fieldset key={index} className="grid gap-3 rounded-md border p-3">
              <legend className="px-1 text-sm font-medium">{row.table || "New state machine"}</legend>
              <GoalTable row={row} change={change} databases={databases} />
              <div className="grid gap-3 sm:grid-cols-2">
                <GoalField row={row} name="column" change={change} />
                <GoalField row={row} name="initial" change={change} />
              </div>
              {row.transitions.map((step, at) => {
                const edit = (key, value) => change("transitions", replaceAt(row.transitions, at, { ...step, [key]: value }));
                return <fieldset key={at} className="grid gap-2 border-t pt-2">
                  <legend className="pr-1 text-sm">{step.name || "New transition"}</legend>
                  <div className="grid gap-3 sm:grid-cols-2">
                    {["name", "from", "to"].map(key => <GoalField key={key} row={step} name={key} change={edit} />)}
                    <CostField row={step} change={edit} />
                  </div>
                  <Button type="button" variant="ghost" className="justify-self-start"
                    onClick={() => change("transitions", row.transitions.filter((_, i) => i !== at))}>Remove transition</Button>
                </fieldset>;
              })}
              <div className="flex flex-wrap gap-2">
                <Button type="button" variant="secondary" onClick={() => change("transitions", [...row.transitions, transition])}>Add transition</Button>
                <Button type="button" variant="ghost" onClick={() => setMachines(machines.filter((_, i) => i !== index))}>Remove state machine</Button>
              </div>
            </fieldset>;
          })}
          <Button type="button" variant="secondary" onClick={() => setMachines([...machines, { ...target, column: "", initial: "", transitions: [transition] }])}>Add state machine</Button>
        </div>
      </Panel>
      {error && <p className="text-sm text-destructive" role="alert">{errorText(error, "Could not save goal planning.")}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="submit" disabled={pending || error?.status === 409}>{pending ? "Saving…" : "Save goal planning"}</Button>
        {error?.status === 409 && <Button type="button" variant="secondary" onClick={reload}>Reload settings and discard draft</Button>}
      </div>
    </fieldset>
  </form>;
}
