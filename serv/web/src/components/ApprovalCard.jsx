import { Button } from "@/components/ui/button";
import { DocumentApproval } from "./DocumentApproval";
import React from "react";
import { Check, X } from "@/components/icons";
import { cn } from "@/lib/utils";
import { decideApproval, fetchApproval } from "@/services/agent";
import { GraphQLBlock } from "@/components/graphql/GraphQLBlock";

// Load the current approval before resuming a goal or reviewing a repair.
export function ApprovalCard({ approval, account, onDecided, onDecision, showReplacement = true }) {
  const goal = approval.preview?.kind === "goal" || approval.id?.startsWith("apr_goal_");
  const [state, setState] = React.useState(() => ({
    status: approval.status || (goal && !onDecision ? "loading" : "pending"),
    error: approval.error || "", result: approval.result || null, outcome: approval.outcome || null,
  }));
  const [deciding, setDeciding] = React.useState("");
  const [repairError, setRepairError] = React.useState("");
  const [refresh, reload] = React.useReducer(n => n + 1, 0);

  React.useEffect(() => {
    if (onDecision) return;
    let cancelled = false;
    fetchApproval(approval.id, account)
      .then((row) => {
        if (!cancelled && row?.status) {
          setState(current => ({
            status: row.status, result: row.result || null, outcome: row.outcome || null,
            error: row.error || (row.status === "pending" && goal ? current.error : ""),
          }));
        }
      })
      .catch(() => {
        if (!cancelled && goal) setState({ status: "unavailable" });
      });
    return () => {
      cancelled = true;
    };
  }, [approval.id, account, onDecision, goal, refresh]);

  const resumeAfter = goal && state.status === "approved" && state.result?.resumeAfter;
  React.useEffect(() => {
    if (!resumeAfter || onDecision) return;
    // The active attempt may have finished since the card was opened.
    const delay = Date.parse(resumeAfter) - Date.now();
    if (!(delay > 0)) return;
    const id = setTimeout(reload, delay + 50);
    return () => clearTimeout(id);
  }, [resumeAfter, onDecision]);

  async function decide(decision) {
    setDeciding(decision);
    setRepairError("");
    try {
      const row = onDecision ? await onDecision(decision) : await decideApproval(approval.id, decision, approval.hash, account);
      setState({ status: row?.status || decision, error: row?.error || "", result: row?.result || null, repair: row?.repair });
      await onDecided?.();
    } catch (error) {
      if (decision === "repair" || decision === "check_commit") setRepairError(error.message || "Couldn’t check the approval.");
      setState((current) => ({ ...current, status: goal && !onDecision ? "loading" : current.status,
        error: error.message || "The decision failed." }));
      // A lost response can follow a successful claim. Read the approval
      // again before offering another decision. Never retry the POST.
      if ((goal || decision === "approve") && !onDecision) reload();
    } finally {
      setDeciding("");
    }
  }

  const pending = state.status === "pending";
  const preview = approval.preview || {};
  if (preview.kind==="document") return <DocumentApproval key={JSON.stringify([account,approval.id,approval.hash])}
    approval={approval} account={account} decide={decide} deciding={deciding} state={state} />;
  const external = preview.kind === "mcp";
  const steps = goal && Array.isArray(preview.steps) ? preview.steps : [];
  const identity = { installation: "Shared across all accounts", account: "Shared in this account", personal: "Your own connection" }[preview.connection];
  const sample = Array.isArray(preview.sample) ? preview.sample.slice(0, 3) : [];
  const configChanges = preview.kind === "config" && Array.isArray(preview.change_summary)
    ? preview.change_summary.filter((change) => typeof change === "string")
    : [];
  const replacement = state.repair?.replacement;
  return (
    <section aria-label="Change awaiting approval" className="grid w-full gap-3 rounded-2xl bg-raised p-4 text-sm shadow-[0_0_0_1px_var(--border),var(--soft-shadow)]">
      <div className="min-w-0">
        <p className="font-semibold first-letter:uppercase">{goal ? preview.repair ? "Review the replacement plan" : "Review the plan" : approval.summary || "Change awaiting approval"}</p>
        <p className="mt-1 text-xs leading-5 text-muted-foreground">
          {goal ? "Each step commits separately. If a later step fails, earlier changes remain. A changed plan needs a new approval."
          : external ? "This sends a write to an external service. Check the destination, identity and arguments. The change may be irreversible." : preview.kind === "config"
            ? "A configuration change, checked but not applied. Only an admin can approve it."
            : preview.available
              ? `A trial run found ${preview.rows ?? 0} ${preview.rows === 1 ? "row" : "rows"} this would change.`
              : `Not previewed: ${preview.reason || "this source cannot be tried safely"}.`}
        </p>
        {configChanges.length > 0 && (
          <ul className="mt-1 list-disc pl-4 text-xs leading-5 text-muted-foreground">
            {configChanges.map((change, index) => <li key={index}>{change}</li>)}
          </ul>
        )}
      </div>
      {approval.expect && (
        <p className="text-xs leading-5 text-muted-foreground">Expected: {approval.expect}{state.outcome ? ` — ${outcomeText(state.outcome)}` : ""}</p>
      )}
      {goal && preview.repair && <GoalRepairDetails repair={preview.repair} />}
      {goal && <GoalSteps steps={steps} cost={preview.cost} result={state.result} status={state.status} added={preview.repair?.added} />}
      {!goal && sample.length > 0 && (
        <div className="grid gap-1 font-mono text-[0.6875rem] text-muted-foreground">
          {sample.map((row, index) => (
            <p key={index} className="truncate" title={JSON.stringify(row)}>{JSON.stringify(row)}</p>
          ))}
        </div>
      )}
      {external ? <div className="grid min-w-0 gap-2 break-words">
        <dl className="grid grid-cols-[6rem_minmax(0,1fr)] gap-2">
          <dt>Server</dt><dd className="break-all">{preview.server}</dd>
          <dt>Connection</dt><dd>{identity}</dd>
          <dt>Tool</dt><dd className="font-mono">{preview.tool}</dd>
        </dl>
        <p className="font-medium">Exact arguments</p>
        <pre dir="ltr" className="max-h-72 overflow-auto whitespace-pre-wrap break-all rounded-lg bg-muted p-3">{preview.arguments?.replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, (char) => "\\u" + char.charCodeAt(0).toString(16).padStart(4, "0"))}</pre>
      </div> : <GraphQLBlock value={approval.query} />}
      {goal && state.status === "loading" ? (
        <p role="status">Checking progress…</p>
      ) : goal && state.status === "unavailable" ? (
        <Button type="button" variant="quiet" onClick={reload}>Check approval again</Button>
      ) : resumeAfter ? (
        <GoalRecovery after={resumeAfter} expiry={approval.expires_at}
          busy={Boolean(deciding)} error={state.error} resume={() => decide("resume")} />
      ) : state.status === "approved" && state.result?.canCheckCommit ? (
        <div className="grid justify-items-start gap-2">
          <p className="text-xs text-muted-foreground">The approval was recorded. Check the database receipt to confirm the change.</p>
          <Button type="button" disabled={Boolean(deciding)} onClick={() => decide("check_commit")}>
            {deciding === "check_commit" ? "Checking commit…" : "Check if the change committed"}
          </Button>
        </div>
      ) : pending ? (
        <div className="flex flex-wrap items-center gap-3">
          <div className="split-pill">
            <Button type="button" variant="ghost" className="font-semibold text-brand" disabled={Boolean(deciding) || (goal && !steps.length)} onClick={() => decide("approve")}>
              <Check aria-hidden="true" className="size-4" />
              {deciding === "approve" ? "Applying…" : external ? "Approve and send" : "Approve"}
            </Button>
            <Button type="button" variant="ghost" disabled={Boolean(deciding)} onClick={() => decide("reject")}>
              <X aria-hidden="true" className="size-4" />
              Reject
            </Button>
          </div>
          {approval.expires_at && <span className="text-xs text-muted-foreground">Expires {formatApprovalTime(approval.expires_at)}</span>}
        </div>
      ) : (
        <p className={cn("text-xs", state.status === "executed" ? "text-success" : state.status === "failed" ? "text-destructive" : "text-muted-foreground")}>
          {goal && state.status === "failed" ? state.error || "Check the committed steps before proposing another change."
          : goal && state.status === "approved" ? "Approved. Check the result before taking further action."
          : external && state.status === "failed" ? state.error || "Check the provider before retrying." : external && state.status === "approved" ? "Approved. Check the provider if the result is unknown." : approvalOutcome(state)}
        </p>
      )}
      {pending && state.error && <p className="text-xs text-destructive">{state.error}</p>}
      {goal && state.result?.canRepair && !replacement && (
        <div className="grid justify-items-start gap-2">
          <Button type="button" variant="secondary" disabled={Boolean(deciding)} onClick={() => decide("repair")}>
            {deciding === "repair" ? "Checking the remaining steps…" : "Find a replacement plan"}
          </Button>
          {state.repair && <GoalRepairStatus status={state.repair.status} />}
        </div>
      )}
      {repairError && <p role="alert" className="text-xs text-destructive">{repairError}</p>}
      {replacement && (showReplacement
        ? <ApprovalCard key={replacement.id} approval={replacement} account={account} onDecided={onDecided} />
        : <p role="status" className="text-xs text-muted-foreground">The replacement plan is ready for review.</p>)}
    </section>
  );
}

function GoalRecovery({ after, expiry, busy, error, resume }) {
  const [now, setNow] = React.useState(Date.now);
  const ready = Date.parse(after);
  const expires = Date.parse(expiry);
  React.useEffect(() => {
    const next = Math.min(...[ready, expires].filter(t => t > now));
    if (!Number.isFinite(next)) return;
    const id = setTimeout(() => setNow(Date.now()), Math.min(2147483647, Math.max(1, next - Date.now())));
    return () => clearTimeout(id);
  }, [ready, expires, now]);
  if (!(now >= ready)) {
    return <p role="status" className="text-xs text-muted-foreground">Approved. The current attempt may still be running. You can check progress after {formatApprovalTime(after)}.</p>;
  }
  const expired = now >= expires;
  return (
    <div className="grid justify-items-start gap-2">
      <p className="text-xs text-muted-foreground">{expired
        ? "Approval expired. Check which steps committed. No further changes will run."
        : "Execution may have stopped. Resuming checks the recorded commits and runs only the remaining approved steps."}</p>
      <Button type="button" disabled={busy} onClick={resume}>
        {busy ? "Checking progress…" : expired ? "Check committed steps" : "Resume plan"}
      </Button>
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    </div>
  );
}

// Values arrive as JSON text so a browser never rounds a large key or amount.
function goalLiteral(value) {
  return String(value).replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, (ch) => "\\u" + ch.charCodeAt(0).toString(16).padStart(4, "0"));
}

function GoalRepairStatus({ status }) {
  const message = {
    resume: "The original route still matches the current records.",
    verified: "The recorded steps reached the requested state.",
    satisfied: "The records already match the requested state.",
    impossible: "No eligible route reaches the requested state.",
    limited: "The planner reached its search limit.",
  }[status];
  return message && <p role="status" className="text-xs text-muted-foreground">{message}</p>;
}

function GoalRepairDetails({ repair }) {
  return (
    <div className="grid gap-2 text-xs text-muted-foreground">
      <p>Cost of the previous remaining steps {repair.previousCost}</p>
      {repair.completed?.length > 0 && <GoalRepairSteps title="Committed in the previous plan" steps={repair.completed} />}
      {repair.removed?.length > 0 && <GoalRepairSteps title="Removed from the previous plan" steps={repair.removed} />}
    </div>
  );
}

function GoalRepairSteps({ title, steps }) {
  return (
    <div>
      <p className="font-medium">{title}</p>
      <ul aria-label={title} className="list-disc pl-4">
        {steps.map((step, index) => <li key={index} dir="ltr" className="break-all">
          <p>{step.action} · {[step.source, step.schema, step.table].filter(Boolean).join(".")} · ID {goalLiteral(step.id)} · Cost {step.cost}</p>
          <GoalStepValues step={step} />
        </li>)}
      </ul>
    </div>
  );
}

function GoalStepValues({ step }) {
  return Object.entries(step.before).map(([key, value]) => (
    <p key={key} className="font-mono text-xs">
      {key} {goalLiteral(value)}{Object.hasOwn(step.after, key) ? " → " + goalLiteral(step.after[key]) : " (required)"}
    </p>
  ));
}

function GoalSteps({ steps, cost, result, status, added }) {
  if (!steps.length) return <p role="alert">The plan is unavailable. Request a fresh proposal.</p>;
  const completed = result?.completed?.length ?? 0;
  return (
    <div className="min-w-0">
      <p className="text-xs text-muted-foreground">{steps.length} {steps.length === 1 ? "step" : "steps"} · Total cost {cost}</p>
      {result?.verified && <p className="text-xs text-success">Requested state verified</p>}
      {result?.replan && <p className="text-xs text-muted-foreground">Review a fresh plan before applying further changes.</p>}
      <ol aria-label="Planned changes" className="divide-y">
        {steps.map((step, index) => (
          <li key={index} className="grid gap-1 break-all py-2" dir="ltr">
            <p className="font-medium">{index + 1}. {step.action} · Cost {step.cost}</p>
            <p className="font-mono text-xs">{[step.source, step.schema, step.table].filter(Boolean).join(".")} · ID {goalLiteral(step.id)}</p>
            <GoalStepValues step={step} />
            {added?.includes(index + 1) && <p className="text-xs text-muted-foreground">Added in this plan</p>}
            {index < completed && <p className="text-xs text-success">Committed</p>}
            {index === completed && result?.unconfirmed && <p className="text-xs text-destructive">Commit unconfirmed</p>}
            {result && index >= completed + (result.unconfirmed ? 1 : 0) && !result.verified &&
              <p className="text-xs text-muted-foreground">{status === "failed" || status === "expired" ? "Skipped" : "Awaiting execution"}</p>}
          </li>
        ))}
      </ol>
    </div>
  );
}

// outcomeText says how a change's outcome check came out.
function outcomeText(outcome) {
  switch (outcome?.status) {
    case "hit":
      return `it did (measured ${outcome.value})`;
    case "miss":
      return `it missed (measured ${outcome.value})`;
    case "error":
      return "the check could not run";
    case "pending":
    case "checking":
      return "checked once its window passes";
    default:
      return "";
  }
}

function approvalOutcome({ status, error }) {
  switch (status) {
    case "executed":
      return "Approved and applied.";
    case "failed":
      return `Approved, but the change failed and nothing was applied${error ? `: ${error}` : "."}`;
    case "rejected":
      return "Rejected. Nothing was changed.";
    case "expired":
      return "Expired. Nothing was changed.";
    case "approved":
      return "Approved. Applying…";
    default:
      return status;
  }
}

function formatApprovalTime(value) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}
