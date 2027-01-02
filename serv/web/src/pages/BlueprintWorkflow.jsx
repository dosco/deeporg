import React from "react";
import { useMutation } from "@/lib/query";
import { BlueprintDetails } from "@/components/BlueprintDecision";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { fetchJSON } from "../services/graphql";
import { useOperatorIdentity } from "../services/identity";
import { blueprintEndpoint } from "./BlueprintFiles";
import { DispatchCheck, TicketEscalation } from "./BlueprintProtocol";
import { BlueprintTeamShare, WorkflowSteps } from "./BlueprintTeam";

const layout = "grid min-w-0 gap-3 [overflow-wrap:anywhere]";

export default function BlueprintWorkflow({ bots, skills, writes, sharing, shared, onClear }) {
  const identity = useOperatorIdentity();
  const [open, setOpen] = React.useState(Boolean(shared));
  const [draft, setDraft] = React.useState({ name: "", check: "payment", outcome: "report" });
  const review = useMutation({
    mutationFn: workflow => fetchJSON(blueprintEndpoint + "?view=protocols", {
      account: identity.accountId, method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action: "review_workflow", workflow, protocol: {} }),
    }),
  });
  const edit = next => {
    review.reset();
    setDraft(current => ({ ...current, ...next }));
  };
  const definition = shared?.workflow || review.data?.workflow;
  const selection = shared ? { team_share: { id: shared.id, version: shared.version } } : { workflow: draft };
  return <article aria-label="Workflow Blueprint" className={layout + " rounded-xl border border-border p-4"}>
    <h3 className="font-semibold">{shared ? shared.workflow.name.replaceAll("-", " ") : "Build a workflow"}</h3>
    {!shared && <Button size="sm" variant="outline" className="justify-self-start" aria-expanded={open}
      onClick={() => setOpen(!open)}>{open ? "Hide workflow" : "Choose workflow steps"}</Button>}
    {open && !shared && <form className={layout} onSubmit={event => { event.preventDefault(); review.mutate(draft); }}>
      <label>Workflow name
        <Input required maxLength={48} pattern="[a-z][a-z0-9]*(\u002d[a-z0-9]+)*" placeholder="paid-orders" value={draft.name} onChange={event => edit({ name: event.target.value })} />
      </label>
      <label>Team check
        <Select value={draft.check} onChange={event => {
          const check = event.target.value;
          edit({ check, outcome: !check ? "escalate" : draft.outcome === "hold" && check !== "payment" ? "report" : draft.outcome });
        }}>
          <option value="payment">Ask Finance about payment</option>
          <option value="packing">Ask the warehouse about packing</option>
          {writes && <option value="">Start with a ticket goal</option>}
        </Select>
      </label>
      <label>What happens next?
        <Select value={draft.outcome} onChange={event => edit({ outcome: event.target.value })}>
          {draft.check && <option value="report">Report the team’s verdict</option>}
          {writes && draft.check === "payment" && <option value="hold">Ask for approval to hold the dispatch</option>}
          {writes && <option value="escalate">{draft.check ? "Ask for approval to escalate a linked ticket" : "Ask for approval to escalate a ticket"}</option>}
        </Select>
      </label>
      {review.error && <p role="alert">{review.error.message}</p>}
      <Button size="sm" type="submit" disabled={review.isPending} className="justify-self-start">Review workflow</Button>
    </form>}
    {open && definition && <>
      {!shared && (sharing?.canShare || sharing?.teams?.length > 0) &&
        <BlueprintTeamShare key={JSON.stringify(draft)} workflow={draft} {...sharing} />}
      {definition.outcome !== "report" && !writes ? <p>This workflow requires access to delegated changes and Inbox approvals.</p> :
        definition.check ? <DispatchCheck key={JSON.stringify(selection)} bots={bots} skills={skills} fixedCheck={definition.check} selection={selection} /> :
        <TicketEscalation key={JSON.stringify(selection)} bots={bots} skills={skills} selection={selection} />}
      <BlueprintDetails label="Workflow steps"><WorkflowSteps workflow={definition} /></BlueprintDetails>
    </>}
    {shared && <Button type="button" variant="ghost" size="sm" className="justify-self-start" onClick={onClear}>Back to workflow builder</Button>}
  </article>;
}
