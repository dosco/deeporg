import React from "react";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { botExtensionSummary, capabilityTitle } from "./extensionAccess";
import { useMutation, useQuery } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { botAction } from "../services/agent";

export function BotDefinition({ bot, skills, extensions = [], publishing = false }) {
  const fields = [
    ["Goals", bot.goals],
    ["Standing instructions", !publishing && (bot.instructions || bot.content)],
    ["Knowledge", bot.knowledge],
    ["Pinned skills", bot.skill_ids?.map((id) => skills.find((skill) => skill.id === id)?.name || "Restricted skill").join(", ")],
    ["Selected capabilities", bot.extension_ids?.map((id) => {
      const item = extensions.find((entry) => entry.id === id && entry.target === "selected" && !entry.restricted && !entry.inactive);
      return item ? capabilityTitle(item) + " · " + botExtensionSummary(item) : "Unavailable capability";
    }).join("\n")],
    ["Conversation starters", bot.starters?.join("\n")],
  ];
  return (
    <dl className="grid gap-3 break-words text-sm">
      {fields.map(([label, value]) => value && (
        <div key={label}>
          <dt className="font-semibold">{label}</dt>
          <dd className="mt-1 whitespace-pre-wrap text-muted-foreground">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

function TestAnswer({ account, bot, question, label }) {
  const run = useMutation({
    mutationFn: () => botAction(account, bot.id, "test", { revision: bot.revision, question }),
  });
  return (
    <div className="grid content-start gap-2">
      <Button type="button" size="sm" variant="outline" disabled={run.isPending} onClick={() => run.mutate()}>
        {run.isPending ? "Running…" : label}
      </Button>
      {run.error && <p role="alert" className="text-destructive">{run.error.message}</p>}
      {run.data && <p role="status" className="whitespace-pre-wrap break-words">{run.data.answer || run.data.status}</p>}
    </div>
  );
}

export function BotTests({ account, bot, live }) {
  const tests = [...(bot.checks || [])];
  for (const check of live?.checks || []) {
    if (!tests.some((test) => test.question === check.question)) tests.push(check);
  }
  if (!tests.length) return null;
  return (
    <section className="grid gap-3 text-sm">
      <h3 className="font-semibold">Test questions</h3>
      <p className="text-muted-foreground">Compare the answers with the expected outcome. Tests use your data access in a fresh, read-only chat. Another member’s draft cannot use your MCP connections.</p>
      {tests.map(({ question, expected }, i) => (
        <div className="grid gap-2 rounded-xl border border-border p-3" key={i}>
          <p className="font-medium">{question}</p>
          <p className="text-muted-foreground">Expected outcome · {expected}</p>
          <div className={live ? "grid gap-3 sm:grid-cols-2" : "grid"}>
            {live && <TestAnswer account={account} bot={live} question={question} label="Run published" />}
            <TestAnswer account={account} bot={bot} question={question} label={live ? "Run draft" : "Run test"} />
          </div>
        </div>
      ))}
    </section>
  );
}

const memoryModes = {
  private: "Only this bot’s notes",
  selected: "This bot’s notes and selected personal memories",
  personal: "This bot’s notes and all my personal memories",
  off: "Off",
};

function MemorySettings({ account, identityKey, bot, settings, save }) {
  const current = settings.mode || "private";
  const [mode, setMode] = React.useState(current);
  const [selected, setSelected] = React.useState(settings.selected || []);
  const choices = useQuery({
    queryKey: ["bot-memory", identityKey, bot.id, "choices"],
    queryFn: () => botAction(account, bot.id, "memory?choices=1"),
    enabled: mode === "selected", staleTime: 0,
  });
  const notes = choices.data?.choices || [];
  const visible = notes.filter((note) => selected.includes(note.selection)).map((note) => note.selection);
  const changed = current !== mode || (mode === "selected" && (visible.length !== (settings.selected || []).length ||
    visible.some((key) => !settings.selected?.includes(key))));
  return (
    <fieldset className="grid gap-2" disabled={save.isPending}>
      <label className="grid gap-2 font-medium">Memory for my chats with {bot.name}
        <Select className="w-full"
          value={mode} onChange={(event) => setMode(event.target.value)}>
          {Object.entries(memoryModes).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </Select>
      </label>
      <p className="text-muted-foreground">{mode === "off" ? "Stops recall and saving. Existing notes and chat history remain." :
        "Only you control this setting. New notes stay private to this bot. Personal memories are read-only in chat and stay out of routines."}</p>
      {mode === "personal" && <p className="text-warning">This includes personal memories you save in the future. The bot can use them in answers and tool requests.</p>}
      {mode === "selected" && <>
        <p>Choose up to 100 memories. If you edit a memory, select it again to share the new text.</p>
        {choices.error ? <p role="alert">{choices.error.message}</p> : !choices.data ? <p>Loading personal memories…</p> :
          !notes.length ? <p>You have no personal memories to select.</p> :
            <div className="grid max-h-48 gap-2 overflow-auto rounded-lg border border-border p-3">
              {notes.map(({ selection, content }) => (
                <label key={selection} className="flex items-start gap-2 break-words">
                  <Input className="mt-1" type="checkbox" checked={selected.includes(selection)}
                    disabled={visible.length >= 100 && !selected.includes(selection)}
                    onChange={(event) => setSelected(event.target.checked ? [...selected, selection] : selected.filter((key) => key !== selection))} />
                  <span className="min-w-0">{content}</span>
                </label>
              ))}
            </div>}
      </>}
      {changed && <Button className="justify-self-start" size="sm" type="button"
        disabled={mode === "selected" && (!choices.data || !!choices.error)}
        onClick={() => save.mutate({ mode, ...(mode === "selected" && { selected: visible }) })}>Save memory settings</Button>}
    </fieldset>
  );
}

export function BotMemory({ bot, account, identityKey, onSuggest }) {
  const [note, setNote] = React.useState("");
  const memories = useQuery({
    queryKey: ["bot-memory", identityKey, bot.id],
    queryFn: () => botAction(account, bot.id, "memory"),
    staleTime: 0,
  });
  const save = useMutation({
    mutationFn: (input) => botAction(account, bot.id, "memory", input),
    onSuccess: (_, input) => {
      if (input.content) setNote("");
      return memories.refetch();
    },
  });
  if (memories.error) return <p role="alert">{memories.error.message}</p>;
  if (!memories.data?.enabled) return null;
  return (
    <section className="grid gap-3 border-t border-border pt-5 text-sm">
      <h3 className="font-semibold">My private memory</h3>
      <MemorySettings key={[bot.id, memories.data.mode, memories.data.selected].join("/")} account={account} identityKey={identityKey} bot={bot} settings={memories.data} save={save} />
      {memories.data.mode !== "off" && <form className="grid gap-2" onSubmit={(event) => { event.preventDefault(); save.mutate({ content: note.trim() }); }}>
        <Textarea aria-label="Private memory" maxLength={2048} rows={2} value={note} onChange={(event) => setNote(event.target.value)}
          placeholder="For my reports, show revenue in euros." />
        <Button className="justify-self-end" size="sm" type="submit" disabled={!note.trim() || save.isPending}>Remember for me</Button>
      </form>}
      {save.error && <p role="alert" className="text-destructive">{save.error.message}</p>}
      {memories.data.memories.map((memory) => (
        <div key={memory.id} className="grid gap-1">
          <p className="whitespace-pre-wrap break-words">{memory.content}</p>
          <div className="flex flex-wrap gap-1">
            {onSuggest && memories.data.can_suggest && <Button size="sm" variant="ghost" onClick={() => onSuggest(memory.content)}>Suggest as bot knowledge</Button>}
            <Button size="sm" variant="ghost" disabled={save.isPending} onClick={() => save.mutate({ forget: memory.id })}>Forget</Button>
          </div>
        </div>
      ))}
    </section>
  );
}
