import { WhoCanSee } from "@/components/WhoCanSee";
import React from "react";
import { ArrowUp, LockKeyhole } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Textarea } from "@/components/ui/textarea";
import { fetchJSON } from "@/services/graphql";

// Private text never enters the shared message map, reply previews, outbox,
// search keys, navigation state or query cache. Replace the whole authorized
// set at every check. An omitted result withdraws it from the screen.
export function usePrivateReplies(endpoint, account, view) {
  const [batch, setBatch] = React.useState(null);
  const ids = new Set();
  if (view) {
    const own = new Set(view.messages.filter((m) => m.author_id === view.me).map((m) => m.id));
    for (const r of view.requests) {
      if (own.has(r.message_id) && ["answered", "withheld"].includes(r.state)) ids.add(r.id);
    }
    for (const m of view.messages) {
      if (m.author_id === view.me && m.bot_id && m.request_id) ids.add(m.request_id);
    }
  }
  const requested = [...ids].slice(-80);
  const query = new URLSearchParams(requested.map((id) => ["request", id])).toString();
  const version = view?.version;
  const me = view?.me;
  // Keep an open discussion mounted while another request finishes.
  // A change in request IDs must never extend a previous authorization.
  React.useEffect(() => {
    if (!batch) return;
    const expiry = setTimeout(() => setBatch(null), 15000);
    return () => clearTimeout(expiry);
  }, [batch]);
  React.useEffect(() => {
    if (!query) { setBatch(null); return; }
    let controller;
    async function check() {
      controller?.abort();
      if (document.hidden) { setBatch(null); return; }
      controller = new AbortController();
      const { signal } = controller;
      try {
        const rows = await fetchJSON(endpoint + "/private?" + query, { account, signal });
        if (signal.aborted) return;
        setBatch({ endpoint, account, version, me, replies: new Map(rows.map((row) => [row.request_id, row])) });
      } catch {
        if (!signal.aborted) setBatch(null);
      }
    }
    void check();
    const refresh = setInterval(check, 6000);
    document.addEventListener("visibilitychange", check);
    window.addEventListener("online", check);
    return () => {
      controller?.abort();
      clearInterval(refresh);
      document.removeEventListener("visibilitychange", check);
      window.removeEventListener("online", check);
    };
  }, [endpoint, account, query, version, me]);
  const visible = new Map();
  if (batch && batch.endpoint === endpoint && batch.account === account && batch.version === version && batch.me === me) {
    for (const id of requested) if (batch.replies.has(id)) visible.set(id, batch.replies.get(id));
  }
  return visible;
}

export function PrivateAnswer({ reply, bot, endpoint, account }) {
  const [open, setOpen] = React.useState(false);
  return <aside className="mt-2 rounded-lg border bg-muted/50 px-3 py-2" aria-label="Private bot reply">
    <div className="flex flex-wrap items-center gap-1.5 text-xs font-medium">
      <LockKeyhole className="size-3.5" aria-hidden="true" />Only visible to you
      <span className="text-muted-foreground">· {bot}</span>
      <WhoCanSee privateReply />
    </div>
    <p className="my-1 whitespace-pre-wrap break-words text-sm leading-relaxed">{reply.content}</p>
    <Button size="sm" variant="outline" onClick={() => setOpen(true)}>Continue privately</Button>
    <Sheet open={open} onOpenChange={setOpen}>
      {open && <PrivateDiscussion reply={reply} bot={bot} endpoint={endpoint + "/private"} account={account} />}
    </Sheet>
  </aside>;
}

function PrivateDiscussion({ reply, bot, endpoint, account }) {
  const [current, setCurrent] = React.useState(null);
  const [draft, setDraft] = React.useState("");
  const [pending, setPending] = React.useState(false);
  const [error, setError] = React.useState("");
  const post = React.useRef(null);
  const end = React.useRef(null);
  const [retry, retryLoad] = React.useReducer((n) => n + 1, 0);
  React.useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const params = new URLSearchParams({ request: reply.request_id, history: reply.request_id });
    fetchJSON(endpoint + "?" + params, { account, signal }).then(([answer]) => {
      if (signal.aborted) return;
      if (!answer) { setCurrent(null); setError("This reply is unavailable."); return; }
      setCurrent((prev) => prev && BigInt(prev.revision) > BigInt(answer.revision) ? prev : answer);
    }).catch(() => {
      if (!signal.aborted) { setCurrent(null); setError("Couldn’t open this discussion."); }
    });
    return () => controller.abort();
  }, [endpoint, account, reply.request_id, reply.revision, retry]);
  React.useEffect(() => () => post.current?.abort(), []);
  React.useEffect(() => { end.current?.scrollIntoView?.({ block: "nearest" }); }, [current, pending]);

  async function ask(event) {
    event.preventDefault();
    if (!current || pending || !draft.trim()) return;
    setPending(true);
    setError("");
    post.current = new AbortController();
    const { signal } = post.current;
    try {
      const answer = await fetchJSON(endpoint, {
        method: "POST", account, signal, headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ request_id: reply.request_id, revision: current.revision, question: draft.trim() }),
      });
      if (!signal.aborted) { setCurrent(answer); setDraft(""); }
    } catch (e) {
      if (signal.aborted) return;
      if ([401, 403, 404].includes(e.status)) setCurrent(null);
      if (e.status === 409 || !e.status) retryLoad();
      setError(e.message);
    } finally {
      if (!signal.aborted) setPending(false);
    }
  }

  return <SheetContent side="right" className="flex min-h-0 flex-col gap-4">
    <SheetHeader>
      <SheetTitle>Private chat with {bot}</SheetTitle>
      <SheetDescription>Only you can see these replies. Follow-ups stay out of the shared conversation.</SheetDescription>
    </SheetHeader>
    <div className="min-h-0 flex-1 space-y-4 overflow-y-auto whitespace-pre-wrap break-words text-sm" aria-live="polite">
      {current && <p>{current.content}</p>}
      {current?.history?.map((turn, i) => <div className="space-y-3" key={i}>
        <p className="rounded-lg bg-muted p-3"><strong className="block">You</strong>{turn.question}</p>
        <p><strong className="block">{bot}</strong>{turn.answer}</p>
      </div>)}
      {pending && <p>Checking…</p>}
      <div ref={end} />
    </div>
    {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    {current?.revision === "13" ? <p className="text-sm">This discussion has reached its 12 follow-up limit.</p> :
      <form className="flex items-end gap-2" onSubmit={ask}>
        <Textarea aria-label="Private message" placeholder="Ask privately…" value={draft} rows={2}
          className="min-w-0 flex-1" disabled={pending} onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => { if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) void ask(e); }} />
        <Button aria-label="Send privately" size="icon" disabled={!current || pending || !draft.trim()}><ArrowUp /></Button>
      </form>}
  </SheetContent>;
}
