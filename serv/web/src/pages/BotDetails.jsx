import React from "react";
import { botExtensionSummary } from "./extensionAccess";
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
    ["Selected extensions", bot.extension_ids?.map((id) => {
      const item = extensions.find((entry) => entry.id === id && entry.target === "selected" && !entry.restricted && !entry.inactive);
      return item ? item.name + " · " + botExtensionSummary(item) : "Unavailable extension";
    }).join("\n")],
    ["Included automatically for you", !publishing && extensions
      .filter((item) => ["all", "custom"].includes(item.target) && !item.restricted && !item.inactive)
      .map((item) => item.name + " · " + botExtensionSummary(item)).join("\n")],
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
      <p className="text-muted-foreground">Only your chats with this bot use these notes. You can also ask the bot to remember a correction in chat.</p>
      <form className="grid gap-2" onSubmit={(event) => { event.preventDefault(); save.mutate({ content: note.trim() }); }}>
        <Textarea aria-label="Private memory" maxLength={2048} rows={2} value={note} onChange={(event) => setNote(event.target.value)}
          placeholder="For my reports, show revenue in euros." />
        <Button className="justify-self-end" size="sm" type="submit" disabled={!note.trim() || save.isPending}>Remember for me</Button>
      </form>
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
