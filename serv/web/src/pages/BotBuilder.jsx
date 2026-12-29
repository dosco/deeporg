import React from "react";
import { botExtensionSummary, capabilityTitle } from "./extensionAccess";
import { useMutation } from "@/lib/query";
import { Plus, X } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { createProfile, updateProfile } from "../services/agent";

const avatars = ["🤖", "📊", "🔎", "🧭", "🎧", "📦", "🌱", "💡"];

function initialDraft(mode, bot, correction) {
  return {
    name: mode === "copy" ? bot.name + " (copy)" : bot?.name || "",
    icon: bot?.icon || "",
    description: bot?.description || "",
    goals: bot?.goals || "",
    instructions: bot?.instructions || "",
    knowledge: [bot?.knowledge, correction].filter(Boolean).join("\n"),
    skill_ids: bot?.skill_ids || [],
    extension_ids: bot?.extension_ids || [],
    starters: bot?.starters || [],
    checks: bot?.checks || [],
  };
}

function ListFields({ title, items, limit, blank, label, onChange, children }) {
  return (
    <fieldset className="grid gap-3">
      <legend className="mb-2 font-medium">{title}</legend>
      {items.map((item, index) => (
        <div key={index} className="flex items-start gap-2">
          <div className="grid min-w-0 flex-1 gap-2">
            {children(item, (value) => onChange(items.map((row, i) => i === index ? value : row)), index + 1)}
          </div>
          <Button type="button" variant="ghost" size="icon" aria-label={"Remove " + label + " " + (index + 1)}
            onClick={() => onChange(items.filter((_, i) => i !== index))}><X /></Button>
        </div>
      ))}
      {items.length < limit && (
        <Button type="button" variant="outline" size="sm" className="justify-self-start" onClick={() => onChange([...items, blank])}>
          <Plus />Add a {label}
        </Button>
      )}
    </fieldset>
  );
}

export default function BotBuilder({ bot, extensions = [], mode, correction, skillsQuery, onCancel, onSaved }) {
  const [draft, setDraft] = React.useState(() => initialDraft(mode, bot, correction));
  const skills = skillsQuery.data || [];
  const choices = extensions.filter((item) => item.target === "selected" && !item.restricted && !item.inactive && !item.blocked);
  const automatic = extensions.filter((item) => ["all", "custom"].includes(item.target) && !item.restricted && !item.inactive && !item.blocked);
  const unavailable = draft.extension_ids.filter((id) => !choices.some((item) => item.id === id));
  const missing = skillsQuery.isSuccess ? draft.skill_ids.filter((id) => !skills.some((skill) => skill.id === id)) : [];
  const save = useMutation({
    mutationFn: () => {
      if (mode === "edit") return updateProfile(bot.id, { ...draft, revision: bot.revision });
      if (mode === "suggest") return createProfile({ ...draft, target_ref: bot.id, catalog_revision: String(bot.revision) });
      return createProfile(draft);
    },
    onSuccess: onSaved,
  });
  const update = (field, value) => setDraft((current) => ({ ...current, [field]: value }));
  const bind = (field) => ({ value: draft[field], onChange: (event) => update(field, event.target.value) });
  function toggleSkill(id) {
    update("skill_ids", draft.skill_ids.includes(id) ? draft.skill_ids.filter((entry) => entry !== id) : [...draft.skill_ids, id]);
  }

  return (
    <form className="grid gap-5 text-sm" onSubmit={(event) => { event.preventDefault(); save.mutate(); }}>
      <fieldset disabled={save.isPending} className="grid min-w-0 gap-5">
        {mode === "edit" && bot.scope === "team" && <p>You'll save a private draft. The current version stays live until an admin approves the update.</p>}
        {mode === "edit" && bot.status === "recommended" && <p>Editing withdraws this version from review. Submit it again after saving.</p>}
        {mode === "suggest" && <p>Review the proposed changes, then save a private draft. You can submit it for admin review from the directory.</p>}
        {mode === "conversation" && <p>Review the draft and remove any details specific to the conversation before sharing.</p>}
        <label className="grid gap-1.5 font-medium">Name<Input {...bind("name")} maxLength={80} required placeholder="Revenue Analyst" /></label>
        <div className="grid gap-2">
          <label htmlFor="bot-avatar" className="font-medium">Avatar</label>
          <div className="flex flex-wrap items-center gap-1">
            <Input id="bot-avatar" className="w-16 text-center" placeholder="A" maxLength={12} {...bind("icon")} />
            {avatars.map((icon) => (
              <Button type="button" variant="ghost" size="icon" key={icon} className="rounded-lg text-lg aria-pressed:bg-accent"
                aria-pressed={draft.icon === icon} onClick={() => update("icon", icon)}>{icon}</Button>
            ))}
          </div>
        </div>
        <label className="grid gap-1.5 font-medium">Description<Input {...bind("description")} maxLength={300} placeholder="When should someone ask this bot?" /></label>
        <label className="grid gap-1.5 font-medium">Goals<Textarea {...bind("goals")} maxLength={2048} rows={2} placeholder="Identify customers at risk of churning." /></label>
        <label className="grid gap-1.5 font-medium">Standing instructions<Textarea {...bind("instructions")} maxLength={2048} rows={4} placeholder="Compare results with the previous month and cite the source." /></label>
        <label className="grid gap-1.5 font-medium">Knowledge<Textarea {...bind("knowledge")} maxLength={8192} rows={4} placeholder="Business definitions and reference material for everyone who uses this bot" /></label>
        <fieldset className="grid max-h-48 gap-2 overflow-auto">
          <legend className="mb-2 font-medium">Pinned skills ({draft.skill_ids.length}/8)</legend>
          {skillsQuery.isPending && <p>Loading skills…</p>}
          {skillsQuery.error && <p role="alert">Couldn't load your skills.</p>}
          {skillsQuery.isSuccess && !skills.length && <p className="text-muted-foreground">Create a skill in Skills to pin it here.</p>}
          {skills.map((skill) => (
            <label key={skill.id} className="flex items-start gap-2">
              <Input type="checkbox" className="mt-1" checked={draft.skill_ids.includes(skill.id)}
                disabled={draft.skill_ids.length >= 8 && !draft.skill_ids.includes(skill.id)} onChange={() => toggleSkill(skill.id)} />
              <span>{skill.name}<span className="ml-2 text-xs text-muted-foreground">{skill.scope === "team" ? "Shared" : "Personal"}</span></span>
            </label>
          ))}
          {missing.map((id) => <Button key={id} type="button" variant="outline" size="sm" onClick={() => toggleSkill(id)}>Remove unavailable skill</Button>)}
        </fieldset>
        {(choices.length + automatic.length + unavailable.length > 0) && <fieldset className="grid gap-2">
          <legend className="mb-2 font-medium">Capabilities for this bot</legend>
          {!!automatic.length && <div className="grid gap-1 text-muted-foreground">
            <p>Included automatically for eligible users</p>
            {automatic.map((item) => <p key={item.id}>{capabilityTitle(item)} · {botExtensionSummary(item)}</p>)}
          </div>}
          {choices.map((item) => <label key={item.id} className="flex items-center gap-2">
            <Input type="checkbox" checked={draft.extension_ids.includes(item.id)}
              disabled={draft.extension_ids.length >= 8 && !draft.extension_ids.includes(item.id)}
              onChange={(event) => update("extension_ids", event.target.checked ? [...draft.extension_ids, item.id] : draft.extension_ids.filter((id) => id !== item.id))} />
            <span>{capabilityTitle(item)} · {botExtensionSummary(item)}</span>
          </label>)}
          {unavailable.map((id) => {
            const item = extensions.find((entry) => entry.id === id && !entry.restricted && entry.blocked);
            return <div key={id} className="grid gap-1">
              {item && <p className="text-warning">{capabilityTitle(item)} · {botExtensionSummary(item)}</p>}
              <Button type="button" variant="outline" onClick={() => update("extension_ids", draft.extension_ids.filter((entry) => id !== entry))}>Remove unavailable capability</Button>
            </div>;
          })}
          <p className="text-xs text-muted-foreground">Personal capabilities must be approved for the account before you share this bot.</p>
        </fieldset>}
        <ListFields title="Conversation starters" label="starter" items={draft.starters} limit={4} blank="" onChange={(rows) => update("starters", rows)}>
          {(starter, set, number) => <Input aria-label={"Starter " + number} value={starter} required maxLength={300}
            placeholder="Which customers are at risk?" onChange={(event) => set(event.target.value)} />}
        </ListFields>
        <ListFields title="Test questions" label="test" items={draft.checks} limit={5} blank={{ question: "", expected: "" }} onChange={(rows) => update("checks", rows)}>
          {(row, set, number) => <>
            <Input aria-label={"Test question " + number} value={row.question} required maxLength={1000} placeholder="Question"
              onChange={(event) => set({ ...row, question: event.target.value })} />
            <Textarea aria-label={"Expected outcome " + number} value={row.expected} required maxLength={1000} placeholder="Expected outcome" rows={2}
              onChange={(event) => set({ ...row, expected: event.target.value })} />
          </>}
        </ListFields>
      </fieldset>
      {save.error && <p role="alert" className="text-destructive">{save.error.message}</p>}
      <div className="sticky bottom-0 flex justify-end gap-2 border-t border-border bg-card py-4">
        <Button type="button" variant="ghost" onClick={onCancel} disabled={save.isPending}>Cancel</Button>
        <Button type="submit" disabled={!draft.name.trim() || missing.length > 0 || unavailable.length > 0 || save.isPending}>
          {mode === "suggest" || (mode === "edit" && (bot.target_ref || bot.scope === "team")) ? "Save draft" : "Save bot"}
        </Button>
      </div>
    </form>
  );
}
