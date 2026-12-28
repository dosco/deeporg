import React from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "react-router-dom";
import { Check, History, Sparkles, Users } from "@/components/icons";
import { Button } from "../components/ui/button";
import { inboxMemberships, inboxRows } from "@/services/accounts";
import { listDecisionMemory } from "../services/agent";
import { DecisionConsent, useDecision } from "./Reviews";
import { ConsensusCard } from "./OrganizationMetrics";

const card = "soft-card grid min-w-0 gap-3 p-4 text-sm leading-5 [overflow-wrap:anywhere] sm:p-5";
const note = "text-xs leading-5 text-muted-foreground";
const date = (at) => new Date(at).toLocaleDateString(undefined, { month: "short", day: "numeric", year: "numeric" });

function useMemoryRows(identityKey, kind, enabled = true, accounts) {
  return useQuery({
    queryKey: ["reviews", identityKey, "memory", kind, inboxMemberships(accounts)], queryFn: () => inboxRows(accounts, (account) => listDecisionMemory(kind, account)),
    enabled, retry: false, gcTime: 0, refetchOnWindowFocus: "always",
    refetchInterval: (query) => kind === "consensus" && query.state.data?.length ? 30000 : false,
  });
}

function Decision({ row }) {
  const decision = useDecision(row);
  return <article className={card}>
    <p className={note}>{row.detail.route} · {date(row.created_at)}</p>
    <div>
      <h3 className="font-semibold text-heading">{row.title}</h3>
      <p>{row.detail.answer}</p>
      {row.detail.personal_cases > 1 && <p className={note}>You received this answer in {row.detail.personal_matches} of {row.detail.personal_cases} matching requests.</p>}
    </div>
    <DecisionConsent row={row} busy={decision.isPending} send={(action, extra) => decision.mutate({ action, ...extra })} />
    {decision.error && <p role="alert">{decision.error.message}</p>}
    <Link className="justify-self-start text-xs underline" to={"/user/agent?thread=" + encodeURIComponent(row.thread_id)}>Open chat</Link>
  </article>;
}

export function DecisionMemory({ identityKey }) {
  const rules = useRuleRows(identityKey, true);
  const decisions = useMemoryRows(identityKey, "decision");
  const [all, setAll] = React.useState(false);
  const rows = decisions.data || [];
  return <>
    <RuleQueue query={rules} />
    {decisions.error ? <p role="alert">Couldn’t load your decisions.</p> : rows.length > 0 && (
      <section className="grid min-w-0 gap-3" aria-label="Decision memory">
        <div>
          <h2 className="flex items-center gap-2 font-semibold text-heading"><History className="size-4" aria-hidden="true" />Decision memory</h2>
          <p className={note}>Your completed requests stay private unless you share them for a team rule.</p>
        </div>
        {(all ? rows : rows.slice(0, 3)).map((row) => <Decision key={row.id + row.version} row={row} />)}
        {rows.length > 3 && <Button className="justify-self-start" size="sm" variant="ghost" onClick={() => setAll(!all)}>{all ? "Show fewer" : `Show all ${rows.length} decisions`}</Button>}
      </section>
    )}
  </>;
}

const labels = {
  suggested: "Suggested", conflict: "Different answers", draft: "Draft", validated: "Validated",
  pending_definition: "Another proposal is pending", endorsed: "Endorsed", published: "Published", dismissed: "Dismissed",
};

function useRuleRows(identityKey, enabled, accounts) {
  const rules = useMemoryRows(identityKey, "rule", enabled, accounts);
  const consensus = useMemoryRows(identityKey, "consensus", enabled, accounts);
  return { data: [rules, consensus].flatMap((query) => query.error ? [] : query.data || []),
    error: rules.error || consensus.error, isLoading: rules.isLoading || consensus.isLoading };
}

export function useInboxRules(identityKey, enabled, accounts) {
  const query = useRuleRows(identityKey, enabled, accounts);
  const data = (query.data || []).filter((row) => row.detail.disagreement || !["dismissed", "published"].includes(row.status));
  return { data, error: query.error, isLoading: query.isLoading };
}

export function RuleQueue({ query }) {
  const rows = query.data || [];
  if (!rows.length && !query.error) return null;
  const proposals = rows.filter((row) => row.kind === "consensus");
  const rules = rows.filter((row) => row.kind === "rule");
  return <>
    {query.error && <p role="alert">Some review proposals couldn’t load. Refresh to try again.</p>}
    {proposals.length > 0 && <section aria-label="Organization proposals" className="grid min-w-0 gap-3">
      <h2 className="flex items-center gap-2 font-semibold text-heading"><Users className="size-4" aria-hidden="true" />Organization proposals</h2>
      {proposals.map((row) => <div key={row.workspace_id + ":" + row.id}>{row.workspace_name && <p className={note}>{row.workspace_name}</p>}<ConsensusCard row={row} /></div>)}
    </section>}
    {rules.length > 0 && <section aria-label="Team rules" className="grid min-w-0 gap-3">
      <h2 className="flex items-center gap-2 font-semibold text-heading"><Users className="size-4" aria-hidden="true" />Team rules</h2>
      {rules.map((row) => <div key={row.workspace_id + ":" + row.id}>{row.workspace_name && <p className={note}>{row.workspace_name}</p>}<Rule row={row} /></div>)}
    </section>}
  </>;
}

function Draft({ row, decision, value, setValue }) {
  const busy = decision.isPending;
  const assist = row.actions.includes("assist_rule");
  const tooLong = new TextEncoder().encode(value.trim()).length > 400;
  return <div className="grid gap-2">
    <label className="grid gap-1 text-xs font-medium">Note for experts, including possible exceptions
      <textarea className="w-full rounded-lg border border-border bg-background p-2 text-sm" rows={2} maxLength={400}
        disabled={busy} value={value} placeholder="Optional. This note won’t change the rule." onChange={(e) => setValue(e.target.value)} />
    </label>
    {tooLong && <p role="alert">Shorten the note to 400 bytes.</p>}
    <div className="flex flex-wrap gap-2">
      <Button size="sm" variant={row.status === "suggested" ? "default" : "secondary"} disabled={busy || tooLong}
        onClick={() => decision.mutate({ action: "draft_rule", value: value.trim() })}>
        {row.status === "validated" ? "Revise draft" : "Save draft"}
      </Button>
      {assist && <Button size="sm" variant="ghost" disabled={busy}
        onClick={() => decision.mutate({ action: "assist_rule" }, { onSuccess: (result) => setValue(result.detail.draft) })}>
        <Sparkles aria-hidden="true" className="size-4" />Ask DeepORG to draft
      </Button>}
    </div>
    {assist && <p className={note}>DeepORG sends only the shared question, options and answer to the configured models. Check the wording before saving.</p>}
  </div>;
}

export function Rule({ row }) {
  const { detail: d, status, actions } = row;
  const decision = useDecision(row);
  const can = (action) => actions?.includes(action);
  const [edit, setEdit] = React.useState(null);
  const value = edit?.version === row.version ? edit.value : d.note || "";
  const dirty = can("draft_rule") && value.trim() !== (d.note || "");
  const setValue = (value) => setEdit({ version: row.version, value });
  const impact = decision.data?.status === status && decision.data?.version === row.version && decision.data?.detail;
  const act = (action, title, variant = "default") => can(action) && (
    <Button size="sm" variant={variant} disabled={decision.isPending || (dirty && ["endorse_rule", "validate_rule"].includes(action))} onClick={() => decision.mutate({ action })}>{title}</Button>
  );
  return <article className={card}>
    <div className={"flex flex-wrap justify-between gap-2 " + note}>
      <span>{d.team} · {d.metric ? "Chat calculation" : "Reviewer guidance"}</span>
      <span className="font-medium text-foreground">{labels[status]}</span>
    </div>
    <h3 className="font-semibold text-heading">{d.question}</h3>
    {d.cases > 0 && <div className="grid min-w-0 gap-2">
      <p className={note}>{d.cases} shared decisions from {d.contributors} requesters · {d.route}</p>
      {d.options.map((option, i) => <div key={option} className="grid gap-1">
        <div className="flex items-center justify-between gap-2">
          <span>{option} {option === d.answer && <Check className="inline size-4" aria-label="Rule choice" />}</span>
          <span className="shrink-0 tabular-nums">{d.counts[i]} of {d.cases}</span>
        </div>
        <div className="h-1 overflow-hidden rounded bg-muted" aria-hidden="true">
          <div className="h-full bg-primary" style={{ width: `${100 * d.counts[i] / d.cases}%` }} />
        </div>
      </div>)}
    </div>}
    {(status === "conflict" || d.disagreement) && <p role="status">{d.disagreement
      ? "A later decision differs. Review the published guidance and withdraw it if needed."
      : "Answers differ. These cases need individual review. A majority can’t set a rule."}</p>}
    {status === "pending_definition" && <p className={note}>{can("replace_draft")
      ? "Another rule is being reviewed for this metric. Replacing it clears its draft and any endorsement. The published definition stays in place."
      : "Finish the pending team definition in Memory before drafting a rule for this metric."}</p>}
    {d.answer && <div className="grid gap-1 rounded-lg border border-border p-3">
      {d.calculation ? <>
        <p className="font-medium">{d.metric} · {d.calculation}</p>
        {d.previous && status !== "published" && <p className={note}>Current team default · {d.previous}</p>}
        <p className={note}>Publishing sets the team default for matching questions in chat. Personal definitions still apply.</p>
      </> : <>
        <p className="font-medium">{d.answer}</p>
        <p className={note}>Reviewers see this suggestion for matching requests. A person still chooses each time.</p>
      </>}
    </div>}
    {d.validated_at && status !== "published" && <p className={note}>Matched every shared decision on {date(d.validated_at)}.{d.endorsed_by && ` Endorsed by ${d.endorsed_by}.`}</p>}
    {d.published_by && <p className={note}>Published by {d.published_by} on {date(d.published_at)}.</p>}
    {impact?.preview && <p role="status">With your access · {impact.prior && `Current ${impact.prior} · `}Proposed {impact.preview}</p>}
    {can("draft_rule") ? <Draft key={row.version} row={row} decision={decision} value={value} setValue={setValue} /> : d.note && <p>Expert note · {d.note}</p>}
    {dirty && can("validate_rule") && <p className={note}>Save your changes before validating or endorsing.</p>}
    {!!actions?.length && <div className="flex flex-wrap gap-2">
      {act("replace_draft", "Replace pending draft", "secondary")}
      {act("validate_rule", status === "validated" ? "Check again" : "Validate rule", status === "validated" ? "secondary" : "default")}
      {act("endorse_rule", "Endorse rule")}
      {act("publish_rule", d.calculation ? "Publish team default" : "Publish guidance")}
      {act("dismiss_rule", "Dismiss", "ghost")}
      {act("reopen_rule", "Reopen proposal", "secondary")}
      {act("withdraw_rule", "Withdraw guidance", "secondary")}
    </div>}
    {decision.isPending && <p role="status" className={note}>Working…</p>}
    {decision.error && <p role="alert" className="text-destructive">{decision.variables.action === "assist_rule"
      ? "DeepORG couldn’t verify a draft. You can write your own note." : decision.error.message}</p>}
  </article>;
}
