import React from "react";
import { useMutation } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { fetchJSON } from "@/services/graphql";

const routes = {
  api: "Console, CLI or API", saved: "Saved query", agent: "Chat or agent", approval: "Approved change",
  schedule: "Schedule or watch", subscription: "Live subscription", document: "Document",
  capture: "Saved report", file: "Attachment", shared: "Shared result", delegated: "Delegated task",
  temporary: "Temporary report", connector: "Connector",
};

function Activity({ row }) {
  const source = !row.kind || row.kind === "source";
  const access = source && (row.current === false ? "No current profile access" :
    row.write_eligible ? (row.write ? "Write eligible" : "Can write where allowed. We can’t tell whether they wrote here.") : "Read only");
  return <>
    <p>{[row.read ? "Read " + row.read : "No read recorded", row.write && "Changed data " + row.write, access].filter(Boolean).join(" · ")}</p>
    {row.activity?.length > 0 && <ul className="mt-1 grid gap-1 border-l pl-3 text-xs text-muted-foreground">
      {row.activity.map((a) => <li key={[a.actor, a.via, a.cached].join("/")}>
        <span className="font-medium text-foreground">{a.actor}</span>
        {" · " + [routes[a.via] || a.via, a.cached && "Cached", a.read && "Read " + a.read, a.write && "Changed " + a.write].filter(Boolean).join(" · ")}
      </li>)}
    </ul>}
  </>;
}

function combineCoverage(previous, next) {
  if (previous === next) return previous;
  return [previous, next].every((value) => ["observed", "partial"].includes(value)) ? "partial" : "unavailable";
}

export default function StandingAccessReview({ url, members = [], inspect }) {
  const roster = new Map(members.map((m) => [m.membership_id, m]));
  function person(row) {
    const member = roster.get(row.membership_id);
    const label = "User " + row.user_id;
    if (!member || member.user_id !== row.user_id) return label;
    return <button className="cursor-pointer break-all text-left font-medium underline" type="button"
      aria-label={"Review access for " + (member.email || label)} onClick={() => inspect(row.membership_id)}>
      {member.email ? member.email + " (" + label + ")" : label}
    </button>;
  }
  const [findings, setFindings] = React.useState(null);
  const review = useMutation({
    mutationFn: (page) => fetchJSON(url + "?" + new URLSearchParams({ review: "standing", ...page })),
    onSuccess: (result, page) => {
      setFindings((current) => page.after_user
        ? {
            ...current,
            coverage: combineCoverage(current.coverage, result.usage_coverage),
            usage: [...current.usage, ...(result.usage || [])],
            team_rights: [...current.team_rights, ...(result.team_rights || [])],
          }
        : { usage: result.usage || [], coverage: result.usage_coverage, days: result.usage_days, similar: result.similar_profiles || [], team_rights: result.team_rights || [] });
    },
  });
  return <details className="rounded-md border p-3 text-sm">
    <summary className="cursor-pointer font-semibold">Review standing access</summary>
    <div className="mt-3 grid gap-2">
      <p className="text-muted-foreground">Compare configured profiles and review who can approve or publish for each team. These rights are assigned separately from data access.</p>
      <Button size="sm" variant="outline" className="justify-self-start" disabled={review.isPending}
        onClick={() => { setFindings(null); review.mutate({}); }}>{review.isPending ? "Checking…" : "Run access review"}</Button>
      {review.error && <p role="alert">{review.error.message}</p>}
      {findings && !review.error && <>
        <h3 className="font-semibold">Recent data access</h3>
        {["observed", "partial"].includes(findings.coverage) ? <>
          <p className="text-muted-foreground">Last {findings.days} days in UTC, including activity before profile changes. Bot and service codes identify the same actor across this account. A blank history does not prove inactivity.</p>
          {findings.coverage === "partial" && <p role="status" className="rounded-md border p-3 font-medium">Records are incomplete for the last {findings.days} days. A missing entry does not mean someone never used their access.</p>}
          {findings.usage.length === 0 && <p>No source access or activity for these members.</p>}
          <ul className="grid gap-3">{findings.usage.map((row) => <li className="min-w-0 break-words" key={[row.membership_id, row.kind, row.source].join("/")}>
            <strong>{person(row)} · {row.source}</strong>
            <Activity row={row} />
          </li>)}</ul>
        </> : <p className="text-muted-foreground">{findings.coverage === "disabled" ? "Usage recording is off. An installation admin can set access_usage_days to 1–365 days to start collecting daily activity." : "Usage could not be verified."}</p>}
        <h3 className="font-semibold">Profiles with matching data rules</h3>
        {findings.similar.length ? <ul>{findings.similar.map((group, index) => <li key={index}>{group.join(" · ")}</li>)}</ul>
          : <p>No matching profiles found.</p>}
        {!!findings.similar.length && <p className="text-muted-foreground">These profiles may serve different audiences for bots, knowledge and memory.</p>}
        <h3 className="font-semibold">Team reviewers and publishers</h3>
        {findings.team_rights.length ? <ul>{findings.team_rights.map((row, index) => (
          <li key={index}>{person(row)} · {row.profile || "No access profile"} · {row.team} · {[row.review && "Reviewer", row.publish && "Publisher"].filter(Boolean).join(", ")}
            {row.profile_change_event && <p className="text-muted-foreground">Retained after a profile change.</p>}
          </li>
        ))}</ul> : <p>No findings in the members checked.</p>}
        {review.data?.next_after_user && <Button size="sm" variant="outline" className="justify-self-start"
          disabled={review.isPending} onClick={() => review.mutate({
            after_user: review.data.next_after_user, revision: review.data.revision,
          })}>Review more members</Button>}
      </>}
    </div>
  </details>;
}
