import React from "react";
import { ArrowRight, ListFilter, ListTodo, Plus, ShieldCheck, X } from "./icons";
import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Select } from "./ui/select";

export function PolicySection({ title, icon: Icon, children, className = "" }) {
  return <section className={"grid min-w-0 content-start gap-3 " + className}>
    <h4 className="flex items-center gap-2 text-sm font-semibold text-heading">
      <Icon aria-hidden="true" className="size-4 shrink-0 text-brand" />{title}
    </h4>
    {children}
  </section>;
}

const item = "grid min-w-0 gap-1 text-[0.8125rem] font-medium";
const box = "grid min-w-0 content-start gap-2 rounded-xl border border-border bg-raised p-3";
const divider = "border-t border-border pt-4";
const pair = "grid min-w-0 grid-cols-2 gap-2";
const hint = "text-[0.8125rem] leading-5 text-muted-foreground";

function Add({ onClick, children }) {
  return <Button type="button" variant="outline" size="sm" className="justify-self-start" onClick={onClick}>
    <Plus aria-hidden="true" />{children}
  </Button>;
}

export function PolicyFields({ draft, field, update, hours, maxHours }) {
  const plan = draft.then.length > 0;
  function editRow(key, index, prop) {
    return { value: draft[key][index][prop], onChange: e => update({
      [key]: draft[key].map((row, i) => i === index ? { ...row, [prop]: e.target.value } : row),
    }) };
  }
  function remove(key, index, name) {
    return <Button type="button" size="toolbar" className="size-8 shrink-0" variant="ghost" aria-label={"Remove " + name + " " + (index + 2)}
      onClick={() => update({ [key]: draft[key].filter((_, i) => i !== index) })}><X aria-hidden="true" /></Button>;
  }
  const condition = (index) => {
    const first = index === -1;
    const suffix = !first && <span className="sr-only"> {index + 2}</span>;
    return <div className="flex min-w-0 items-end gap-1" key={index}>
      <div className={pair + " flex-1"}>
        <label className={item}>Filter field{suffix}<Input required placeholder="region" {...(first ? field("matchField") : editRow("and", index, "field"))} /></label>
        <label className={item}>Equals{suffix}<Input required maxLength={128} placeholder="US" {...(first ? field("equals") : editRow("and", index, "equals"))} /></label>
      </div>
      {first ? draft.and.length > 0 && <span aria-hidden="true" className="size-8 shrink-0" /> : remove("and", index, "condition")}
    </div>;
  };
  const step = index => {
    const first = index === -1;
    const suffix = !first && <span className="sr-only"> {index + 2}</span>;
    const value = key => first ? field(key === "field" ? "fields" : key) : editRow("then", index, key);
    return <div key={index} className={box}>
      <div className="flex min-h-6 items-center justify-between gap-2">
        <span className="text-xs font-semibold text-muted-foreground">Step {index + 2}</span>
        {!first && remove("then", index, "step")}
      </div>
      <div className="grid min-w-0 grid-cols-2 gap-2 @md:grid-cols-3">
        <label className={item + " col-span-2 @md:col-span-1"}>Field to change{suffix}<Input required placeholder="priority" {...value("field")} /></label>
        <label className={item}>Current value{suffix}<Input required maxLength={128} placeholder="normal" {...value("from")} /></label>
        <label className={item}>Proposed value{suffix}<Input required maxLength={128} placeholder="high" {...value("to")} /></label>
      </div>
    </div>;
  };
  return <>
    <PolicySection title="Which records qualify?" icon={ListFilter} className={divider}>
      <p className={hint}>Every condition must match exactly. Choose fields the steps below will leave unchanged.</p>
      {condition(-1)}
      {draft.and.map((_, i) => condition(i))}
      {draft.and.length < 5 && <Add onClick={() => update({ and: [...draft.and, { field: "", equals: "" }] })}>Add condition</Add>}
    </PolicySection>
    <PolicySection title="What should change?" icon={ListTodo} className={divider}>
      {step(-1)}
      {draft.then.map((_, i) => step(i))}
      {draft.then.length < 5 && <Add onClick={() => update({ approval: "ask", then: [...draft.then, { field: "", from: "", to: "" }] })}>Add step</Add>}
      {plan && <p className={hint}>DeepORG needs a registered action for each step in this order. If a step fails, earlier changes stay in place.</p>}
    </PolicySection>
    <PolicySection title="Approval and limits" icon={ShieldCheck} className={divider}>
      {plan ? <p className="text-sm font-medium">Review one plan per record in Inbox.</p> :
        <label className={item}>Approval for each change<Select {...field("approval")}>
          <option value="ask">Ask me in Inbox</option>
          <option value="auto">Act automatically when installation rules allow</option>
        </Select></label>}
      <div className={pair + " @md:grid-cols-3"}>
        <label className={item}>Daily limit (UTC)<Input type="number" min="1" max={Math.min(50, Number(draft.limit))} required {...field("daily")} /></label>
        <label className={item}>Maximum uses<Input type="number" min="1" max="1000" required {...field("limit")} /></label>
        <label className={item + " col-span-2 @md:col-span-1"}>Hours of access<Input type="number" min="1" required max={maxHours} {...field("hours")} value={draft.hours && String(hours)} /></label>
      </div>
      <p className={hint}>All monitors share these limits. Each proposal uses one allowance, including a rejected plan.</p>
    </PolicySection>
  </>;
}

export function policyDate(seconds) {
  return new Date(seconds * 1000).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

export function RecordActionPolicySummary({ policy, scope, limit }) {
  const steps = 1 + (policy.then?.length || 0);
  return <p className="max-w-prose leading-5">
    <strong>{scope.table}</strong> · {steps === 1 ? scope.fields[0] + " from " + scope.from + " to " + scope.to : steps + " changes per record"}.
    {" "}{policy.automatic ? "Automatic when installation rules allow. Other changes go to Inbox." : "Each record goes to Inbox for approval."}
    {" "}Up to {policy.daily} per UTC day and {limit} total.
  </p>;
}

export function RecordActionPolicy({ policy, scope, limit, expires }) {
  const conditions = [policy, ...(policy.and || [])];
  const steps = [{ field: scope.fields[0], from: scope.from, to: scope.to }, ...(policy.then || [])];
  return <div className="@container grid min-w-0 gap-4 text-sm [overflow-wrap:anywhere]">
    <div className="grid gap-4 @2xl:grid-cols-2">
      <PolicySection title="Match all conditions" icon={ListFilter} className="@2xl:grid-rows-[auto_1fr]">
        <div className={box}>
          <strong className="text-sm">{scope.source}.{scope.table}</strong>
          {conditions.map((c, i) => <div key={i} className="flex flex-wrap items-baseline gap-x-1.5">
            <span>{c.field}</span><span className="text-muted-foreground">equals</span><strong className="whitespace-pre-wrap">{c.equals}</strong>
          </div>)}
        </div>
      </PolicySection>
      <PolicySection title={steps.length > 1 ? "Changes in order" : "Change"} icon={ListTodo} className="@2xl:grid-rows-[auto_1fr]">
        <ol className={box}>
          {steps.map((s, i) => <li key={i} className="flex items-center gap-2">
            <span className="grid size-6 shrink-0 place-items-center rounded-full bg-muted text-xs font-semibold">{i + 1}</span>
            <div className="grid min-w-0 flex-1 gap-0.5">
              <strong>{s.field}</strong>
              <div className="flex flex-wrap items-center gap-x-2 whitespace-pre-wrap">
                <span>{s.from}</span><ArrowRight className="size-4 text-muted-foreground" aria-hidden="true" /><span className="sr-only">to</span><strong>{s.to}</strong>
              </div>
            </div>
          </li>)}
        </ol>
      </PolicySection>
    </div>
    <PolicySection title="Approval and limits" icon={ShieldCheck} className={divider}>
      <p>{steps.length > 1 ? "Approve one plan per record in Inbox. Completed steps stay committed if the plan stops." :
        policy.automatic ? "Allow automatic changes when installation rules permit them. Other changes need your approval in Inbox." : "Each record needs your approval in Inbox."}</p>
      <p className={hint}>Up to {policy.daily} per UTC day and {limit} in total across all monitors. Each proposal counts once, even if rejected.</p>
      {expires && <p className="text-xs font-medium">Expires {policyDate(expires)}</p>}
    </PolicySection>
  </div>;
}
