import React from "react";
import { useQuery } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import RecurringDraft from "./BlueprintRecurringDraft";
import { SuggestedPolicy } from "../components/Layout/AccessGrants";
import { fetchJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { BlueprintLesson, blueprintEndpoint, useBlueprintAction } from "./BlueprintFiles";

export default function BlueprintAgent({ selectedCheck, skillRequest, onClose, canSave, canDraftPolicy, canDraftRecurring, bots, skills, onRunning }) {
  const [mode, setMode] = React.useState(skillRequest ? "recurring" : selectedCheck && canSave ? "count" : "");
  const identity = useOperatorIdentity();
  const query = useQuery({
    queryKey: ["blueprint-agent-checks", operatorIdentityKey(identity)],
    queryFn: () => fetchJSON(blueprintEndpoint + "?view=agent", { account: identity.accountId }),
    enabled: mode === "count" || mode === "recurring",
    staleTime: 0,
    retry: false,
  });
  return <section aria-label="Blueprint Agent" className="grid min-w-0 gap-3 rounded-xl border border-border p-4">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h2 className="font-semibold text-heading">Blueprint Agent</h2>
      {mode && <Button size="sm" variant="ghost" onClick={() => { setMode(""); onClose?.(); }}>Close draft</Button>}
    </div>
    {!mode && <div className="flex flex-wrap gap-2">
      {canDraftRecurring && <Button size="sm" onClick={() => setMode("recurring")}>Draft a recurring Blueprint</Button>}
      {canSave && <Button size="sm" variant="outline" onClick={() => setMode("count")}>Draft from a check or count</Button>}
      {canDraftPolicy && <Button size="sm" variant="outline" onClick={() => setMode("policy")}>Draft an action policy</Button>}
    </div>}
    {mode === "recurring" && canDraftRecurring && <RecurringDraft skillRequest={skillRequest} query={query} account={identity.accountId} bots={bots} skills={skills} onRunning={onRunning} />}
    {mode === "count" && canSave && <CountDraft query={query} selectedCheck={selectedCheck} />}
    {mode === "policy" && canDraftPolicy && <PolicyDraft onRunning={onRunning} />}
  </section>;
}

function PolicyDraft({ onRunning }) {
  const identity = useOperatorIdentity();
  const [instruction, setInstruction] = React.useState("");
  const [saved, setSaved] = React.useState("");
  const action = useBlueprintAction();
  const proposal = action.data;
  const question = proposal?.question;
  if (saved) return <div className="grid gap-3 text-sm">
    <p role="status"><strong>{saved}</strong> saved in My access. Choose it under “When the threshold is breached” when setting up a scheduled count.</p>
    <Button className="justify-self-start" onClick={onRunning}>Open Running</Button>
  </div>;
  if (proposal?.policy && proposal.review) return <div className="grid min-w-0 gap-2">
    <details className="text-sm">
      <summary className="cursor-pointer">Your request</summary>
      <p className="mt-2 whitespace-pre-wrap [overflow-wrap:anywhere]">{instruction}</p>
    </details>
    <SuggestedPolicy account={identity.accountId} proposal={proposal} saved={setSaved} cancel={action.reset} />
  </div>;
  return <form className="grid min-w-0 gap-3 text-sm" onSubmit={event => {
    event.preventDefault();
    if (!instruction.trim() || action.isPending) return;
    action.mutate({ action: "draft_blueprint", draft_kind: "action_policy", instruction });
  }}>
    <label className="grid min-w-0 gap-2 font-medium">What should happen when a count crosses its threshold?
      <Textarea required disabled={action.isPending} rows={4} maxLength={2000} value={instruction}
        className="font-normal" aria-describedby="policy-guidance"
        onChange={event => setInstruction(event.target.value)}
        placeholder="For tickets in the west region and support queue, raise priority from normal to high, then change status from open to escalated. Up to 3 per day, 20 total, for 7 days." />
    </label>
    <p id="policy-guidance" className="max-w-prose text-muted-foreground">Include the table, which records qualify, each old and new value, daily and total limits, and a duration. Drafts start with Inbox approval.</p>
    {question && <p role="status" className="border-l-2 border-brand pl-3">{question} Update your request above.</p>}
    {action.error && <p role="alert">{action.error.message}</p>}
    <Button className="justify-self-start" type="submit" disabled={action.isPending || !instruction.trim()}>
      {action.isPending ? "Checking policy…" : "Draft policy for review"}
    </Button>
  </form>;
}

function CountDraft({ selectedCheck, query }) {
  const [check, setCheck] = React.useState(selectedCheck || "");
  const [instruction, setInstruction] = React.useState("");
  const action = useBlueprintAction();
  const checks = query.data?.checks || [];
  const sources = query.data?.sources || [];
  const source = sources.find(item => item.id === check);
  const found = Boolean(source) || checks.some(item => item.id === check);
  const selection = source ? { source: check } : { task: check };
  const proposal = action.data?.review ? action.data : null;
  return <>
    {query.error ? <p role="alert">{query.error.message}</p> :
      query.isLoading ? <p role="status">Finding your verified checks…</p> :
      !checks.length && !sources.length ? <p>Start with a published count or save a check from the catalog. You can use either as an example for a draft.</p> :
      <form className="grid min-w-0 gap-3" onSubmit={event => {
        event.preventDefault();
        if (found && instruction.trim()) action.mutate({ action: "draft_blueprint", ...selection, instruction });
      }}>
        <label>Verified check
          <Select required disabled={action.isPending} value={found ? check : ""} onChange={event => { setCheck(event.target.value); setInstruction(""); action.reset(); }}>
            <option value="">Choose a check or count</option>
            {[["Saved checks", checks], ["Published counts", sources.filter(item => item.kind === "metric")],
              ["Tasks", sources.filter(item => item.kind === "task")], ["Routines", sources.filter(item => item.kind === "routine")]]
              .map(([label, items]) => items.length > 0 && <optgroup key={label} label={label}>
                {items.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
              </optgroup>)}
          </Select>
        </label>
        {source && <p className="text-sm text-muted-foreground">DeepORG checks the count using your access. The draft saves a name and maximum. Each person chooses their own published count, bot and skill. The original schedule stays in place. You can schedule the new report once you save its task.</p>}
        <label>What should the draft capture?
          <Textarea required disabled={action.isPending} maxLength={2000} value={instruction} onChange={event => { setInstruction(event.target.value); action.reset(); }}
            placeholder={source ? "Call it queue-size and flag counts above five." : "Turn this check into a Blueprint and flag more than five overdue invoices."} />
        </label>
        <Button type="submit" size="sm" className="justify-self-start" disabled={action.isPending || !found || !instruction.trim()}>
          {action.isPending ? "Checking the report…" : "Ask Blueprint Agent"}
        </Button>
      </form>}
    {action.error && <p role="alert">{action.error.message}</p>}
    {action.data?.question && <p role="status">{action.data.question}</p>}
    {found && (proposal || (source && !action.isPending)) &&
      <BlueprintLesson key={proposal?.review || check} {...selection} proposal={proposal} />}
  </>;
}
