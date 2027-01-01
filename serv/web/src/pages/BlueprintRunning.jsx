import React from "react";
import { ReportMonitor } from "./StandingBlueprint";
import { useQuery } from "@/lib/query";
import { Link } from "@/app/router";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { fetchJSON } from "../services/graphql";
import { blueprintEndpoint } from "./BlueprintFiles";

const states = {
  needs_review: "Waiting for team review", ready: "Team verdict available",
  within_target: "Within target", above_target: "Above target", executed: "Applied",
  failed: "Needs attention", pending: "Waiting for approval", approved: "In progress",
};

function count(value, label) {
  return (value || 0) + " " + label + (value === 1 ? "" : "s");
}

export default function BlueprintRunning() {
  const identity = useOperatorIdentity();
  const query = useQuery({
    queryKey: ["blueprint-running", operatorIdentityKey(identity)],
    queryFn: () => fetchJSON(blueprintEndpoint + "?view=running", { account: identity.accountId }),
    staleTime: 0, refetchInterval: 30000, retry: false,
  });
  const assignments = query.data?.assignments || [];
  if (query.error) return <p role="alert">{query.error.message}</p>;
  if (query.isLoading) return <p role="status">Loading your Blueprint assignments…</p>;
  return <section aria-label="Your Blueprint assignments" className="grid min-w-0 gap-3">
    {!assignments.length && <p>You have no open report or workflow assignments.</p>}
    {assignments.map(item => <article key={item.task} className="grid min-w-0 gap-2 rounded-xl border border-border p-4 [overflow-wrap:anywhere]">
      <h3 className="font-semibold">{item.name.replaceAll("-", " ")}</h3>
      <p>{states[item.state] || item.state.replaceAll("_", " ")}{item.last && " · " + new Date(item.last).toLocaleString()}</p>
      <p>{item.shared_version ? "Shared version " + item.shared_version.slice(0, 12) : "Private assignment"}{item.local_digest && " · Definition " + item.local_digest.slice(0, 12)}</p>
      {item.kind === "report" ? <p>{count(item.checks, "recorded check")} · {item.within_target || 0} within target</p> :
        <p>{count(item.approvals, "approval request")} · {count(item.verified, "verified outcome")}</p>}
      {item.kind === "report" && query.data?.can_monitor && <ReportMonitor task={item.task} maximum={item.maximum} monitoring={item.monitoring} />}
      {item.verdict && <p>Recorded team verdict · {item.verdict.replaceAll("_", " ")}</p>}
      {item.draft_calls > 0 && <p>Blueprint Agent drafting in the last 48 hours · {count(item.draft_calls, "model call")} · {count(item.draft_tokens, "token")}</p>}
      <Link className="justify-self-start underline" to={"/user/tasks?task_id=" + encodeURIComponent(item.task)}>Open task</Link>
    </article>)}
  </section>;
}
