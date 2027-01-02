import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { BlueprintDecision, BlueprintDetails } from "@/components/BlueprintDecision";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { fetchJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";

export const blueprintEndpoint = "/api/v1/agent/profiles/blueprints";

export function useBlueprintLibrary(enabled) {
  const identity = useOperatorIdentity();
  return useQuery({
    queryKey: ["blueprint-library", operatorIdentityKey(identity)],
    queryFn: () => fetchJSON(blueprintEndpoint, { account: identity.accountId }),
    enabled, retry: false, staleTime: 0,
  });
}

export function useBlueprintAction(name) {
  const client = useQueryClient();
  const identity = useOperatorIdentity();
  const scope = operatorIdentityKey(identity);
  return useMutation({
    mutationFn: body => fetchJSON(blueprintEndpoint, {
      account: identity.accountId, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
    }),
    onSuccess: (result, cmd) => {
      if (cmd.action === "request_skill") client.invalidateQueries({ queryKey: ["reviews"] });
      if (cmd.action === "save" && cmd.approved_skill) {
        client.invalidateQueries({ queryKey: ["agent-skills", scope] });
        client.invalidateQueries({ queryKey: ["skill-management", scope] });
      }
      if (["save", "install", "apply", "adopt_team"].includes(cmd.action)) {
        client.invalidateQueries({ queryKey: ["blueprint-library", scope] });
      }
      if (["share_team", "withdraw_team", "suggest_correction", "dismiss_correction", "publish_correction", "rollback_team"].includes(cmd.action)) {
        client.invalidateQueries({ queryKey: ["blueprint-team-library", scope] });
      }
      if (["adopt_team", "share_team", "publish_correction", "rollback_team", "apply"].includes(cmd.action)) {
        client.invalidateQueries({ queryKey: ["blueprint-team-history", scope] });
      }
      if (cmd.action === "apply") {
        client.invalidateQueries({ queryKey: ["blueprint-options", scope, name] });
        client.invalidateQueries({ queryKey: ["blueprint-exchange", scope] });
      }
      if (!result.task) return;
      client.invalidateQueries({ queryKey: ["blueprint-running", scope] });
      client.invalidateQueries({ queryKey: ["blueprint-options", scope, name] });
      if (cmd.action === "activate") client.invalidateQueries({ queryKey: ["blueprint-agent-checks", scope] });
      client.invalidateQueries({ queryKey: ["agent-threads"] });
      client.invalidateQueries({ queryKey: ["mission"] });
    },
  });
}

function ActionState({ action }) {
  if (action.error) return <p role="alert">{action.error.message}</p>;
  if (action.isPending) return <p role="status">Checking Blueprint…</p>;
  return null;
}

export function FileReview({ text, decision }) {
  const file = JSON.parse(text);
  const b = file.blueprint;
  return <div className="grid min-w-0 gap-2 rounded-lg bg-muted p-3">
    <p><strong className="break-all">{b.name}</strong> · Suggested maximum {file.maximum}</p>
    {decision}
    <BlueprintDetails label="Review the complete file and dependencies">
      <p>Version {b.version} · {b.role.id} bot · {b.role.skill.replaceAll("-", " ")} skill.</p>
      <p>Uses a published count of {b.metric.id.replaceAll("-", " ")}{b.metric.window === "before" ? " before a date you choose" : ""}. {file.examples.length} sample checks passed.</p>
      <pre className="max-h-64 overflow-auto rounded-lg bg-background p-2 text-xs">{text}</pre>
    </BlueprintDetails>
  </div>;
}

export function BlueprintImport({ drafts = [] }) {
  const action = useBlueprintAction();
  const [error, setError] = React.useState("");
  const [reading, setReading] = React.useState(false);
  async function inspect(event) {
    const input = event.currentTarget;
    const file = input.files?.[0];
    if (!file) return;
    input.value = "";
    action.reset();
    setError("");
    if (file.size > 8192) return setError("Choose a Blueprint JSON file up to 8 KB.");
    setReading(true);
    try {
      action.mutate({ action: "inspect", file: await file.text() });
    } catch {
      setError("Could not read this file.");
    } finally {
      setReading(false);
    }
  }
  const result = action.data;
  return <details className="min-w-0 rounded-xl border border-border p-3">
    <summary className="cursor-pointer font-medium">Import a Blueprint</summary>
    <div className="mt-3 grid min-w-0 gap-3">
      <label>Blueprint JSON file
        <Input type="file" accept=".json,application/json" disabled={reading || action.isPending} onChange={inspect} />
      </label>
      {error && <p role="alert">{error}</p>}
      <ActionState action={action} />
      {result && action.variables.action === "inspect" && <>
        <FileReview text={result.file} decision={
          drafts.some(d => d.blueprint.name === result.name && (d.retired || d.digest !== JSON.parse(result.file).digest))
            ? <p role="status">Open the existing Blueprint and choose Manage releases to compare this file.</p>
            : <BlueprintDecision effect="Publisher unverified. Save as a private draft and choose your bot and data during setup.">
              <Button size="sm" disabled={action.isPending} onClick={() => action.mutate({ action: "install", file: result.file, review: result.review })}>Save private draft</Button>
            </BlueprintDecision>
        } />
      </>}
      {result && action.variables.action === "install" && <p className="break-all" role="status">{result.name} {result.existing ? "is already in your catalog." : "was saved as a private draft."} Choose Try here to connect it to your data.</p>}
    </div>
  </details>;
}

export function BlueprintExport({ name }) {
  const action = useBlueprintAction();
  const review = action.data;
  function download() {
    action.mutate({ action: "export", name, review: review.review }, {
      onSuccess: ({ file }) => {
        const link = document.createElement("a");
        link.href = URL.createObjectURL(new Blob([file], { type: "application/json" }));
        link.download = name + ".blueprint.json";
        link.click();
        setTimeout(() => URL.revokeObjectURL(link.href), 1000);
      },
    });
  }
  return <div className="grid min-w-0 gap-3">
    <Button size="sm" variant="outline" disabled={action.isPending} className="justify-self-start"
      onClick={() => review ? action.reset() : action.mutate({ action: "review", name })}>{review ? "Close file review" : "Review export"}</Button>
    <ActionState action={action} />
    {review && <>
      <FileReview text={review.file} decision={
        <BlueprintDecision effect="Download the name, count method, target and sample checks. Review the name and target before sharing the file.">
          <Button size="sm" disabled={action.isPending} onClick={download}>Approve and download</Button>
        </BlueprintDecision>
      } />
      {action.variables.action === "export" && <p role="status">Download requested.</p>}
    </>}
  </div>;
}

export function ChatBlueprintDraft({ draft }) {
  const [reviewing, setReviewing] = React.useState(false);
  return <Card as="article" compact aria-label="Blueprint draft" className="w-full max-w-[68ch] min-w-0">
    <div>
      <p className="text-muted-foreground">Blueprint draft</p>
      <h3 className="font-semibold text-heading">{draft.name}</h3>
    </div>
    <p>Flag counts above {draft.maximum}. The verified count of {draft.example.value} is {draft.passed ? "within" : "above"} the target.</p>
    <Button type="button" size="sm" variant="outline" className="justify-self-start" aria-expanded={reviewing}
      onClick={() => setReviewing(value => !value)}>{reviewing ? "Close review" : "Review and save draft"}</Button>
    {reviewing && <BlueprintLesson task={draft.task} proposal={draft} inChat />}
  </Card>;
}

export function BlueprintLesson({ task, source, proposal, inChat }) {
  const selection = source ? { source } : { task };
  const example = useBlueprintAction();
  const trial = useBlueprintAction();
  const [name, setName] = React.useState(proposal?.name ?? "");
  const [maximum, setMaximum] = React.useState(String(proposal?.maximum ?? ""));
  const [edited, setEdited] = React.useState(false);
  const verified = proposal?.example || example.data;
  const checked = trial.data || (!edited && !trial.error && proposal);
  const saved = trial.data && trial.variables.action === "save";
  function submit(e) {
    e.preventDefault();
    trial.mutate({ action: checked ? "save" : "teach", ...selection, name, maximum: Number(maximum), expected: verified.value, review: checked?.review || verified.review });
  }
  return <div className="grid min-w-0 gap-2">
    {!proposal && <Button size="sm" variant="outline" className="justify-self-start" disabled={example.isPending || trial.isPending}
      onClick={() => { trial.reset(); verified ? example.reset() : example.mutate({ action: "example", ...selection }); }}>
      {verified ? "Close lesson" : source ? "Set the target manually" : "Teach from this check"}
    </Button>}
    <ActionState action={example} />
    {saved ? <p className="break-all" role="status">{checked.name} {checked.existing ? "already exists in your catalog." : "was saved as a private draft."}</p> :
      verified && <form className="grid min-w-0 gap-3 rounded-lg bg-muted p-3" onSubmit={submit}>
        <p>{inChat && <strong>Source check. </strong>}{verified.summary}</p>
        <p>Review the name and target for the private draft. If you edit either field, run the check again before saving.</p>
        <label>Shareable name
          <Input required maxLength={48} pattern="[a-z][a-z0-9]*(\u002d[a-z0-9]+)*" placeholder="collections-check" value={name}
            onChange={e => { trial.reset(); setEdited(true); setName(e.target.value); }} />
        </label>
        <label>{source || inChat ? "Maximum count" : "Corrected maximum"}
          <Input type="number" required min="0" max="1000000000" step="1" value={maximum}
            onChange={e => { trial.reset(); setEdited(true); setMaximum(e.target.value); }} />
        </label>
        <ActionState action={trial} />
        {inChat && trial.error && [409, 422].includes(trial.error.status) && <p>Ask for a fresh draft in this chat if the verified check has changed.</p>}
        {checked && <p role="status">Verified count of {verified.value} is {checked.passed ? "within" : "above"} the new target. All synthetic checks passed.</p>}
        <Button type="submit" size="sm" disabled={trial.isPending} className="justify-self-start">{checked ? (proposal || source ? "Save Blueprint draft" : "Save corrected draft") : source ? "Test target" : "Test correction"}</Button>
      </form>}
  </div>;
}
