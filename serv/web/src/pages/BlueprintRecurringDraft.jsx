import React from "react";
import { Link } from "@/app/router";
import SkillTrial from "./BlueprintSkillTrial";
import { useMutation, useQueryClient } from "@/lib/query";
import { useChatArtifact, useChatArtifactPolling } from "@/lib/chat-artifacts";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { RecordActionPolicy } from "@/components/RecordActionPolicy";
import { saveSuggestedPolicy } from "@/components/Layout/AccessGrants";
import { blueprintEndpoint, useBlueprintAction } from "./BlueprintFiles";
import { Actor, Choice, blueprintBots } from "./BlueprintProtocol";
import { CountTargets, postMonitor, ReportMonitor, reportMonitorURL } from "./StandingBlueprint";

const example = "Have Support lead use Ticket triage to check Open tickets every 15 minutes. Open a case above 10 and close it after two checks at 5 or less. For tickets in the west region and support queue, raise priority from normal to high, then change status from open to escalated. Ask me about up to 3 records a day, 20 total, for 7 days.";

export default function RecurringDraft({ account, skillRequest, query, bots, skills, onRunning }) {
  const [improveSkill, setImproveSkill] = React.useState(false);
  const [draftSkill, setDraftSkill] = React.useState(false);
  const [choices, setChoices] = React.useState({});
  const [showChoices, setShowChoices] = React.useState(false);
  const [zone, setZone] = React.useState(() => Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC");
  const [instruction, setInstruction] = React.useState("");
  const action = useBlueprintAction();
  const [resume, setResume] = React.useState(skillRequest);
  const loaded = React.useRef("");
  React.useEffect(() => {
    if (resume && loaded.current !== resume) {
      loaded.current = resume;
      action.mutate({ action: "draft_blueprint", draft_kind: "recurring", skill_request: resume });
    }
  }, [resume, action]);
  if (resume && !action.data?.recurring) {
    if (!action.error && !action.data?.question) return <p role="status">Checking the approved skill and refreshing your count and policy…</p>;
    return <div role="alert" className="grid gap-2 justify-items-start text-sm">
      {action.error?.message || action.data.question}
      <Button variant="outline" onClick={() => { setResume(""); action.reset(); }}>Start a new draft</Button>
    </div>;
  }
  if (query.error) return <p role="alert">{query.error.message}</p>;
  if (!query.data) return <p role="status">Finding published counts…</p>;
  const counts = query.data.sources?.filter(item => item.kind === "metric" && item.default_database) || [];
  if (!counts.length) return <p>Publish a count in your default database to set up monitoring with an action policy.</p>;
  const eligible = blueprintBots(bots, skills);
  const shared = bots.filter(b => b.tier === "approved" && !b.target_ref && !b.read_only && b.runs_as !== "service");
  const targets = [{ id: "default", name: "My primary bot" }, ...shared];
  const createSkill = draftSkill || !skills.length;
  const sample = createSkill ? example.replace("Have Support lead use Ticket triage to check Open tickets", "Check Open tickets") : example;
  const { source, profile, skill: skillID } = choices;
  const ready = zone.trim() && instruction.trim() && (!source || counts.some(c => c.id === source)) &&
    (!profile || (createSkill ? targets : eligible).some(b => b.id === profile && (!skillID || b.skill_ids?.includes(skillID)))) &&
    (!skillID || skills.some(s => s.id === skillID));
  const draft = action.data;
  const edit = change => {
    setResume("");
    action.reset();
    setChoices({ ...choices, ...change });
  };
  if (draft?.recurring && draft.policy && draft.example && draft.review) {
    const { mapping } = draft.recurring;
    const match = draft.match || choices;
    const metric = counts.find(c => c.id === match.source);
    const proposed = draft.skill;
    const bot = (proposed && !proposed.previous ? targets : eligible).find(b => b.id === match.profile);
    const existing = skills.find(s => s.id === match.skill && bot?.skill_ids.includes(s.id));
    const skill = proposed || existing;
    if ((proposed?.previous && (!existing || Number(existing.revision) !== proposed.previous.revision)) ||
        (proposed && (!proposed.passed || proposed.id !== match.skill || match.profile !== (proposed.shared?.profile || "default"))) ||
        !metric || !bot || !skill || bot.id !== mapping.profile || skill.id !== mapping.skill ||
        (source && source !== metric.id) || (profile && profile !== bot.id) || (skillID && skillID !== skill.id)) {
      return <p role="alert">Your count, bot or skill changed. <Button variant="outline" onClick={() => edit({ profile: "", skill: "" })}>Review selection</Button></p>;
    }
    return <RecurringReview draft={draft} instruction={instruction} metric={metric} bot={bot} skill={skill}
      account={account} revise={() => { setResume(""); action.reset(); }} changeSelection={() => {
        edit(proposed ? { source: metric.id, profile: "", skill: "" } : match);
        setDraftSkill(false);
        setShowChoices(true);
      }} onRunning={onRunning} />;
  }
  return <form className="@container grid min-w-0 gap-4 text-sm" onSubmit={event => {
    event.preventDefault();
    if (ready && !action.isPending) action.mutate({
      action: "draft_blueprint", draft_kind: "recurring", instruction, zone: zone.trim(),
      ...(!createSkill && improveSkill && { improve_skill: true }), ...(createSkill && { draft_skill: true }), ...(source && { source }), ...((profile || skillID) && { mapping: { profile: profile || undefined, skill: skillID || undefined } }),
    }, { onSuccess: result => {
      if (result.question && result.match && !result.skill) {
        setShowChoices(true);
        setChoices(createSkill ? { ...choices, source: result.match.source } : { ...choices, ...result.match });
      }
    } });
  }}>
    <label className="grid min-w-0 gap-2 font-medium">What should the bot monitor and do?
      <Textarea required rows={5} maxLength={2000} disabled={action.isPending} value={instruction} placeholder={sample}
        className="font-normal" onChange={event => { action.reset(); setInstruction(event.target.value); }} aria-describedby="recurring-guidance" />
    </label>
    <div className="flex flex-wrap items-start justify-between gap-2">
      <p id="recurring-guidance" className="max-w-prose text-muted-foreground">Describe the count, schedule, thresholds, changes and limits. {createSkill
        ? profile && profile !== "default"
          ? "I’ll test the new skill before you choose whether to send it to the bot owner for approval."
          : !profile && shared.length > 0 ? "Name a shared bot or choose one below to request owner approval. Otherwise I’ll draft a private skill for your primary bot."
          : "I’ll draft a private skill for your primary bot and test it on sample counts before you decide whether to save it."
        : improveSkill ? "I’ll test the current instructions first. If a check fails, I’ll revise them and rerun the same checks."
        : "I’ll look for a count, bot and skill you can use. You review each plan in Inbox."}</p>
      {!instruction && <Button type="button" size="sm" variant="outline" onClick={() => setInstruction(sample)}>Try example</Button>}
    </div>
    {draft?.question && <p role="status" className="border-l-2 border-brand pl-3">{draft.question}</p>}
    {draft?.skill && <SkillTrial skill={draft.skill} shared={!!draft.match?.profile && draft.match.profile !== "default"} />}
    {draft?.skill_check && <SkillTrial skill={draft.skill_check} />}
    {!createSkill && <label className="flex cursor-pointer items-center gap-2">
      <Input type="checkbox" checked={improveSkill} disabled={action.isPending} onChange={e => {
        setImproveSkill(e.target.checked);
        action.reset();
      }} />
      Test and improve an existing skill
    </label>}
    {!!skills.length && <label className="flex cursor-pointer items-center gap-2">
      <Input type="checkbox" checked={draftSkill} disabled={action.isPending} onChange={e => {
        setDraftSkill(e.target.checked);
        setImproveSkill(false);
        edit({ profile: "", skill: "" });
      }} />
      Draft and test a new skill
    </label>}
    {createSkill && shared.length > 0 && <Choice optional label="Bot for the new skill" value={profile || ""} options={targets}
      onChange={profile => edit({ profile, skill: "" })} />}
    <details open={showChoices} onToggle={event => setShowChoices(event.currentTarget.open)} className="border-t pt-3">
      <summary className="cursor-pointer font-medium text-heading">
        {source || profile || skillID ? "Review your choices" : createSkill ? "Choose count or time zone" : "Choose count, bot or skill"} <span className="font-normal text-muted-foreground"> · {zone}</span>
      </summary>
      <fieldset disabled={action.isPending} className="grid min-w-0 gap-3 pt-4 @lg:grid-cols-2 [&_label]:grid [&_label]:min-w-0 [&_label]:gap-1.5 [&_label]:font-medium">
        <Choice optional label="Published count" value={source} options={counts} onChange={source => edit({ source })} />
        <label>Schedule time zone<Input required value={zone} onChange={e => { action.reset(); setZone(e.target.value); }} /></label>
        {!createSkill && <Actor optional role="this count" fields={choices} edit={edit} bots={bots} skills={skills} />}
      </fieldset>
    </details>
    {action.error && <p role="alert">{action.error.message}</p>}
    <Button className="justify-self-start" type="submit" disabled={action.isPending || !ready}>
      {action.isPending ? (createSkill || improveSkill ? "Drafting and testing…" : "Checking your request…") : createSkill ? "Draft Blueprint and test skill" : improveSkill ? "Test current skill" : "Review Blueprint and policy"}
    </Button>
  </form>;
}

export function ChatRecurringBlueprint({ thread, message }) {
  const { account, client, queryKey, status, url } = useChatArtifact({
    kind: "recurring-blueprint", endpoint: blueprintEndpoint, params: { view: "chat_setup" }, thread, message,
  });
  const pendingApproval = status.data?.skill_status === "pending";
  useChatArtifactPolling(status.refetch, pendingApproval);
  const [preview, setPreview] = React.useState(null);
  const command = useMutation({
    mutationFn: body => postMonitor(url, account, body),
    onMutate: () => setPreview(null),
    onSuccess: ({ preview, ...saved }, body) => {
      client.setQueryData(queryKey, saved);
      setPreview(preview || null);
      if (body.action === "request_skill") client.invalidateQueries({ queryKey: ["reviews"] });
      if (body.action === "save" || body.action === "start") {
        for (const key of ["blueprint-library", "blueprint-running", "blueprint-agent-checks", "standing-blueprint", "watches", "reviews", "mission", "agent-skills", "skill-management", "access-grants"]) {
          client.invalidateQueries({ queryKey: [key] });
        }
      }
    },
    onError: () => void status.refetch(),
  });
  const setup = status.data;
  const draft = setup?.draft?.proposal;
  const complete = setup?.blueprint_saved && setup.task && setup.schedule_saved && (!draft?.policy || setup.policy_saved);
  const monitorStatus = setup?.blocked ? "Needs attention" : setup?.running ? "Running" : preview ? "Ready to start" : "Needs current count and access review";
  const error = status.error || command.error;
  return <Card as="article" compact aria-label="Recurring Blueprint draft" className="w-full max-w-[68ch] min-w-0">
    <div className="grid min-w-0 gap-4 text-sm">
      <p className="text-muted-foreground">Recurring Blueprint draft</p>
      {!setup && !error && <p role="status">Loading saved setup…</p>}
      {draft && <dl aria-label="Setup progress" className="grid gap-x-4 gap-y-1 rounded-lg border p-3 sm:grid-cols-2 [&>dd]:font-medium">
        {setup.skill_status && <><dt>Skill approval</dt><dd>{{ review: "Needs review", pending: "Awaiting Inbox approval", approved: "Approved in Inbox", closed: "Closed" }[setup.skill_status]}</dd></>}
        <dt>Blueprint</dt><dd>{setup.blueprint_saved ? "Saved" : "Needs review and save"}</dd>
        <dt>Count task</dt><dd>{setup.task ? "Saved" : "Needs setup"}</dd>
        <dt>Schedule</dt><dd>{setup.schedule_saved ? "Saved" : "Needs setup"}</dd>
        <dt>Action permissions</dt><dd>{setup.policy_saved ? "Saved" : draft.policy ? "Needs review and save" : "No new permissions needed"}</dd>
        <dt>Monitoring</dt><dd>{monitorStatus}</dd>
      </dl>}
      {setup?.notice && <p role="status">{setup.notice}</p>}
      {setup?.blocked && <p role="alert">{setup.blocked}</p>}
      {error && <p role="alert">{error.message}</p>}
      {status.error && <Button variant="outline" className="justify-self-start" onClick={() => void status.refetch()}>Reload setup</Button>}
      {draft && <RecurringReview draft={draft} account={account} chat={{ setup, command }}
        metric={{ id: draft.match.source, name: setup.draft.count_name }} bot={{ name: setup.draft.bot_name }} skill={{ name: setup.draft.skill_name }} />}
      {pendingApproval && <div className="grid justify-items-start gap-2">
        <p>Open the request in <Link to="/user/inbox" className="underline">Inbox</Link>. You can return to this chat when the skill is ready.</p>
        <Button variant="outline" onClick={() => void status.refetch()}>Check approval status</Button>
      </div>}
      {setup?.running && <ReportMonitor task={setup.task} maximum={draft?.recurring.mapping.maximum} monitoring onStop={status.refetch} />}
      {complete && !setup.running && !setup.blocked && !status.error && <div className="grid justify-items-start gap-2 border-t pt-3">
        {preview?.review ? <>
          <p role="status"><strong>Current count {preview.reading.count}</strong> · {preview.reading.breach ? "Threshold crossed" : "Within threshold"}</p>
          <p>{draft.policy ? "The saved action policy and schedule passed the current checks. Each proposed change goes to Inbox for approval." : "Current count access and the saved schedule passed the checks. Cases and recoveries go to Inbox."}</p>
          <Button disabled={command.isPending || status.isFetching} onClick={() => command.mutate({ action: "start", review: preview.review })}>Start monitoring</Button>
          <Button variant="outline" disabled={command.isPending} onClick={() => command.mutate({ action: "preview" })}>Review again</Button>
        </> : <Button disabled={command.isPending} onClick={() => command.mutate({ action: "preview" })}>
          {command.isPending ? "Checking setup…" : "Review current count and permissions"}
        </Button>}
      </div>}
    </div>
  </Card>;
}

function RecurringReview({ account, draft, instruction, metric, bot, skill, revise, changeSelection, onRunning, chat }) {
  const inChat = Boolean(chat);
  const client = useQueryClient();
  const { recurring: plan, policy, example } = draft;
  const { mapping, count, cron, zone } = plan;
  const blueprint = useBlueprintAction(mapping.name);
  const shared = draft.skill?.shared;
  const revision = draft.skill?.previous;
  const recipient = revision ? "the skill owner" : "the owner of " + bot.name;
  const [approved, setApproved] = React.useState(false);
  const chatComplete = chat?.setup.blueprint_saved && chat.setup.task && chat.setup.schedule_saved && (!policy || chat.setup.policy_saved);
  const chatCanSave = chat && !chat.setup.blocked && !chat.setup.running && !chatComplete && chat.setup.skill_status !== "pending";
  const schedule = chat?.setup.schedule_saved ? { ...plan, next: chat.setup.next_check, expires_at: chat.setup.schedule_expires_at } : plan;
  const busy = chat ? chat.command.isPending : false;
  const crossed = count.direction === "above" ? Number(example.value) > count.threshold : Number(example.value) < count.threshold;
  // These writes have separate reviews. Keep completed steps on retry and
  // never continue to another write after leaving the account or draft.
  const progress = React.useRef({});
  const mounted = React.useRef(true);
  React.useLayoutEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const step = progress.current;
  const save = useMutation({
    mutationFn: async () => {
      if (draft.skill && !approved) return;
      if (shared) return blueprint.mutateAsync({ action: "request_skill", approved_skill: draft.skill, review: draft.review });
      const generation = client.generation;
      const current = () => mounted.current && client.generation === generation;
      if (!step.saved) step.saved = await blueprint.mutateAsync({
        ...(draft.skill && { approved_skill: draft.skill }),
        action: "save", source: metric.id, name: mapping.name, maximum: mapping.maximum, expected: example.value, review: plan.save_review,
      });
      if (!current()) return;
      if (!step.task) {
        const report = await blueprint.mutateAsync({ action: "activate", mapping, review: example.review });
        if (!report?.task) throw new Error("The count task could not be confirmed.");
        step.task = report.task;
      }
      if (!current()) return;
      if (policy && !step.grant) {
        const grant = await saveSuggestedPolicy(client, account, draft);
        if (!grant?.id || !grant.authority) throw new Error("Check the saved policy in My access.");
        step.grant = { id: grant.id, authority: grant.authority };
      }
      if (!current()) return;
      const url = reportMonitorURL(step.task);
      if (!step.clock) {
        // A lost clock response is ambiguous. Don't create a second watch.
        step.creatingClock = true;
        const result = await postMonitor(url, account, {
          action: "clock", cron, name: zone,
        });
        if (!result.clock) throw new Error("Check the schedule in Running.");
        step.clock = result.clock;
        step.creatingClock = false;
        client.invalidateQueries({ queryKey: ["watches"] });
        client.invalidateQueries({ queryKey: ["standing-blueprint", step.task] });
      }
      if (!current()) return;
      const monitor = { mode: "draft", watch: step.clock, zone, count: { ...count, ...(step.grant && { grant: step.grant }) } };
      const preview = await postMonitor(url, account, { action: "preview", monitor });
      if (!preview.review || preview.state !== "preview") throw new Error("Review monitoring in Running.");
      return { monitor, preview };
    },
  });
  if (save.data && shared) return <div role="status" className="grid gap-2 text-sm">
    <strong>{shared.private ? "Your revision is ready in Inbox" : "Sent to " + recipient}</strong>
    <p>Follow the request in <Link className="underline" to="/user/inbox">Inbox</Link>. Once the skill is {shared.private ? "saved" : "published"}, open the request to review the latest count and finish setup. Monitoring hasn’t started.</p>
  </div>;
  if (save.data) return <div className="grid min-w-0 gap-3">
    <p role="status" className="text-sm">{policy ? "Blueprint and policy saved." : "Blueprint saved."} Review the latest count before you start.</p>
    <ReportMonitor task={step.task} setup={save.data} maximum={mapping.maximum} onRunning={onRunning} />
  </div>;
  const setup = <>
    <div className="grid min-w-0 gap-3 rounded-xl border bg-raised p-4">
      <div className="flex flex-wrap items-center gap-3">
        <strong className="text-3xl tabular-nums text-heading">{example.value}</strong>
        <div className="grid min-w-0 flex-[1_1_11rem] gap-1"><strong>{metric.name}</strong>
          {inChat && <span className="text-xs text-muted-foreground">Draft count</span>}
          <span className="text-xs text-muted-foreground">Report maximum {mapping.maximum}</span>
        </div>
        <Badge variant={crossed ? "warning" : "success"}>{crossed ? "Threshold crossed" : "Within threshold"}</Badge>
      </div>
      <div className="flex flex-wrap items-center gap-x-6 gap-y-2 border-t pt-3">
        <dl className="grid min-w-0 flex-[1_1_16rem] grid-cols-2 gap-3">
          <div><dt className="text-xs text-muted-foreground">Bot</dt><dd className="font-medium">{bot.name}</dd></div>
          <div><dt className="text-xs text-muted-foreground">Skill</dt><dd className="font-medium">{skill.name}</dd></div>
        </dl>
        {!step.saved && changeSelection && <Button variant="outline" size="sm" disabled={save.isPending} onClick={changeSelection}>Change selection</Button>}
      </div>
      <CountTargets rule={count} clock={schedule} />
    </div>
    {draft.skill && !shared && <SkillTrial skill={draft.skill} />}
    {policy ? <section aria-label={chat?.setup.policy_saved ? "Saved permissions" : "Proposed permissions"} className="grid min-w-0 gap-2">
      {inChat && <h3 className="font-semibold text-heading">{chat.setup.policy_saved ? "Saved permissions" : "Proposed permissions"}</h3>}
      <h4 className="text-base font-semibold text-heading">{policy.name}</h4>
      <RecordActionPolicy policy={policy.action_policy} scope={policy.scope} limit={policy.limit} expires={policy.expires_at} />
    </section> : <p>Cases and recoveries go to your Inbox. This monitor needs no new action permissions.</p>}
  </>;
  return <div className="@container grid min-w-0 gap-4 text-sm [overflow-wrap:anywhere]">
    <div className="flex flex-wrap items-baseline justify-between gap-2">
      <h3 className="text-base font-semibold text-heading first-letter:uppercase">{mapping.name.replaceAll("-", " ")}</h3>
      {instruction ? <details><summary className="cursor-pointer text-muted-foreground">Your request</summary><p className="mt-2 whitespace-pre-wrap">{instruction}</p></details>
        : !inChat && <Badge variant="success">{skill.tier === "observed" ? "Private skill approved" : "Shared skill approved"}</Badge>}
    </div>
    {draft.skill_check && <>
      <p role="status">The current skill passed all five checks. No changes are needed.</p>
      <SkillTrial skill={draft.skill_check} />
    </>}
    {shared ? <>
      <SkillTrial skill={draft.skill} shared={!shared.private} />
      <details open={inChat || undefined}>
        <summary className="cursor-pointer font-medium">Your private count, schedule and policy</summary>
        <div className="mt-3 grid min-w-0 gap-3">{setup}</div>
      </details>
    </> : setup}
    {shared && (!chat || chatCanSave) ? <div className="grid gap-1 border-t pt-3">
      <strong>{shared.private ? "Review your private revision in Inbox" : "Request approval from " + recipient}</strong>
      {revision && <p>Running count assignments keep their current instructions. New assignments can use version {revision.revision + 1} after approval.</p>}
      {shared.private ? <p>Only you can use this skill. You’ll confirm the change before saving it.</p> : <>
      <p>The owner and any required publisher will see the skill instructions and test results. These include the filters, changes and limits. Your original request and live count stay private.</p>
      <p>{shared.audience} will be able to use the published skill. You’ll finish setting up your Blueprint after approval.</p></>}
    </div> : !inChat && <p className="border-t pt-3 text-muted-foreground">{policy ? "Save the private Blueprint, policy and 30-day schedule." : "Save the private Blueprint and 30-day schedule."} You choose when to start.</p>}
    {draft.skill && (chat ? chatCanSave && !chat.setup.blueprint_saved : !step.saved) && <label className="flex cursor-pointer items-start gap-2 font-medium">
      <Input type="checkbox" className="mt-0.5" checked={approved} disabled={save.isPending || busy} onChange={e => setApproved(e.target.checked)} />
      <span>{shared?.private ? "Send this revision to my Inbox for approval." : shared ? "I’m ready to share these instructions for review and publication." : "I approve saving this private skill in Skills and attaching it to this Blueprint."}
        {draft.skill.expires_at && <span className="mt-1 block text-xs font-normal text-muted-foreground">
          Review expires at {new Date(draft.skill.expires_at * 1000).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" })} local time.
        </span>}
      </span>
    </label>}
    {save.error && <div role="alert" className="grid gap-1">
      <p>{save.error.message}</p>
      {step.saved && <p>Saved so far — Blueprint{draft.skill && ", private skill"}{step.task && ", count task"}{step.grant && ", action policy"}{step.clock && ", schedule"}. Monitoring has not started.</p>}
      {step.creatingClock && !inChat && <p>Check Running for the schedule before creating another one.</p>}
    </div>}
    {chatCanSave && <Button className="justify-self-start" disabled={busy || (!!draft.skill && !chat.setup.blueprint_saved && !approved)}
      onClick={() => chat.command.mutate(shared ? { action: "request_skill" } : { action: "save", expected: example.value })}>
      {shared ? (busy ? "Sending…" : shared.private ? "Send to Inbox" : "Request owner approval") : busy ? "Saving setup…" : "Save and review monitor"}
    </Button>}
    {!inChat && <div className="flex flex-wrap gap-2">
      {!step.creatingClock && <Button disabled={save.isPending || (!!draft.skill && !approved)} onClick={() => save.mutate()}>
        {shared ? (save.isPending ? "Sending…" : shared.private ? "Send to Inbox" : "Request owner approval") : save.isPending ? "Saving setup…" : save.error ? "Retry setup" : "Save and review monitor"}
      </Button>}
      {step.task && save.error && <Button variant="outline" onClick={onRunning}>Open Running</Button>}
      {!step.grant && revise && <Button disabled={save.isPending} variant="outline" onClick={revise}>Revise request</Button>}
    </div>}
  </div>;
}
