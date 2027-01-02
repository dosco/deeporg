import { WhoCanSee } from "@/components/WhoCanSee";
import React from "react";
import { PrivateAnswer, usePrivateReplies } from "./ConversationPrivate";
import { Link, useNavigate, useSearchParams } from "@/app/router";
import { ArrowUp, Bot, MessagesSquare, Plus, Users, X } from "@/components/icons";
import { MessageAvatar } from "@/components/ui/message";
import { MessageScroller, MessageScrollerItem } from "@/components/ui/message-scroller";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Select } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { useQuery, useQueryClient } from "@/lib/query";
import { listProfiles } from "@/services/agent";
import { accountURL } from "@/services/accounts";
import { fetchJSON } from "@/services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "@/services/identity";
import { readEvents } from "@/services/sse";

const path = "/user/conversations";
const api = "/api/v1/agent/threads";
const quiet = "text-xs text-muted-foreground";
const errorStyle = "text-sm text-destructive break-words";
const href = (id) => path + "?" + new URLSearchParams({ id });
const newer = (a, b) => BigInt(a || 0) > BigInt(b || 0);
const blankDraft = { text: "", targets: [], parent: "", replace: null, audience: "" };
const newClientID = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, "0")).join("");
const messageTime = (value) => new Date(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(\.\d+)?$/.test(value)
  ? value.replace(" ", "T") + "Z" : value).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
const pendingRequest = (request) => ["queued", "running"].includes(request?.state);
const states = {
  queued: "Waiting to start",
  running: "Checking",
  withheld: "Couldn’t share a verified answer here",
  failed: "Couldn’t finish the check",
  cancelled: "Stopped",
  replaced: "Replaced by a correction",
  expired: "The check expired",
};

function post(url, body, account) {
  return fetchJSON(url, { account, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
}

function ConversationAvatar({ name, bot }) {
  if (bot) {
    return <MessageAvatar aria-hidden="true" className="bg-teal/15 text-teal ring-1 ring-inset ring-teal/25"><Bot className="size-4" /></MessageAvatar>;
  }
  const initials = name.trim().split(/[\s._-]+/).filter(Boolean).slice(0, 2)
    .map(word => Array.from(word)[0].toUpperCase()).join("");
  return <MessageAvatar aria-hidden="true" className="bg-secondary text-secondary-foreground ring-1 ring-inset ring-border">{initials || "?"}</MessageAvatar>;
}

function mergeMessages(first, second) {
  const next = new Map(first.map((row) => [row.id, row]));
  for (const row of second) next.set(row.id, row);
  return [...next.values()].sort((a, b) => newer(a.seq, b.seq) ? 1 : -1);
}

function mergeRequests(first, second) {
  const next = new Map(first.map((row) => [row.id, row]));
  for (const row of second || []) if (!newer(next.get(row.id)?.version, row.version)) next.set(row.id, row);
  return [...next.values()];
}

function useConversationFeed(endpoint, account, onRoomChange) {
  const [view, setView] = React.useState(null);
  const [error, setError] = React.useState(null);
  const [loadingHistory, setLoadingHistory] = React.useState(false);
  const active = React.useRef(null);
  const refresh = React.useRef(() => {});
  const update = React.useCallback((next) => {
    active.current = next;
    setView(next);
  }, []);
  React.useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let busy = false;
    let again = false;
    let reset = false;
    let retry = 1000;
    let timer;
    async function sync(force = false) {
      reset ||= force;
      if (busy) { again = true; return; }
      busy = true;
      try {
        do {
          again = false;
          const previous = reset ? null : active.current;
          reset = false;
          const params = new URLSearchParams();
          const verified = new Set();
          if (previous) {
            params.set("after", previous.tail);
            params.set("revision", previous.revision);
            const questions = new Set(previous.requests.filter((r) => r.state !== "answered").map((r) => r.message_id));
            for (const message of previous.messages.filter((row) => row.bot_id || questions.has(row.id)).slice(-80)) {
              params.append("verify", message.id);
              verified.add(message.id);
            }
          }
          const page = await fetchJSON(endpoint + "/messages?" + params, { account, signal });
          if (signal.aborted) return;
          const current = active.current;
          if (previous && current?.version !== page.version && !page.reset) {
            update(null);
            reset = true;
            again = true;
            continue;
          }
          const same = previous && current?.version === page.version && !page.reset;
          const confirmations = same && current.hasNewer ? [] : page.messages;
          const rows = mergeMessages(same ? current.messages : [], [...confirmations, ...(page.withdrawn || [])]).slice(-200);
          const requests = mergeRequests(same ? current.requests.filter((r) => !verified.has(r.message_id)) : [], page.requests)
            .filter((request) => rows.some((row) => row.id === request.message_id));
          const questions = new Set(requests.filter((r) => r.state !== "answered").map((r) => r.message_id));
          const protectedIDs = new Set(rows.filter((row) => row.bot_id || questions.has(row.id)).slice(-80).map((row) => row.id));
          const messages = rows.map((row) => row.bot_id && !protectedIDs.has(row.id)
            ? { id: row.id, seq: row.seq, content: "Open this message to check access." } : row);
          const tail = page.messages.at(-1)?.seq || (same ? previous.tail : page.head);
          update({ ...page, messages, tail,
            earlier: same ? current.earlier || messages.length === 200 : page.earlier, hasNewer: same && current.hasNewer,
            requests: requests.filter((r) => r.state === "answered" || protectedIDs.has(r.message_id)),
          });
          setError(null);
          if (page.more && tail !== previous?.tail) again = true;
        } while (again && !signal.aborted);
      } catch (cause) {
        if (signal.aborted) return;
        if ([401, 403, 404].includes(cause.status)) update(null);
        else if (active.current) {
          // Keep drafts and plain posts on a transient transport failure.
          update({ ...active.current, requests: [], messages: active.current.messages.map((row) => row.bot_id
            ? { id: row.id, seq: row.seq, content: "Reconnecting to check access…" } : row) });
          reset = true;
        }
        setError(cause);
      } finally {
        busy = false;
      }
    }
    refresh.current = sync;
    async function connect() {
      try {
        const response = await fetch(accountURL(endpoint + "/events", account), {
          signal, credentials: "same-origin", headers: { Accept: "text/event-stream" },
        });
        if (!response.ok || !response.body) { void sync(); return; }
        retry = 1000;
        for await (const { event } of readEvents(response)) {
          if (signal.aborted) break;
          if (event === "access") {
            update(null);
            void sync(true);
            return;
          }
          void sync();
          onRoomChange();
        }
      } catch {
        if (!signal.aborted) void sync();
      } finally {
        if (!signal.aborted) {
          timer = setTimeout(connect, retry);
          retry = Math.min(8000, retry * 2);
        }
      }
    }
    const resume = () => { if (!document.hidden) void sync(); };
    const fallback = setInterval(resume, 6000);
    void sync();
    void connect();
    window.addEventListener("online", resume);
    document.addEventListener("visibilitychange", resume);
    return () => {
      controller.abort();
      clearTimeout(timer);
      clearInterval(fallback);
      window.removeEventListener("online", resume);
      document.removeEventListener("visibilitychange", resume);
    };
  }, [endpoint, account, onRoomChange, update]);

  async function history(params, setCursor = false) {
    setLoadingHistory(true);
    try {
      const page = await fetchJSON(endpoint + "/messages?" + new URLSearchParams(params), { account });
      if (active.current?.version !== page.version) {
        void refresh.current(true);
        return;
      }
      const current = active.current;
      const rows = setCursor ? page.messages : mergeMessages(current.messages, page.messages);
      const messages = rows.slice(0, 200);
      update({ ...current, earlier: page.earlier, messages, requests: mergeRequests(current.requests, page.requests)
        .filter((request) => messages.some((row) => row.id === request.message_id)),
        hasNewer: setCursor ? page.more : current.hasNewer || rows.length > messages.length });
      return true;
    } catch (cause) {
      setError(cause);
    } finally {
      setLoadingHistory(false);
    }
  }
  return { view, error, loadingHistory, history, refresh };
}

function Room({ id, account, drafts, outbox, onRoomChange, initialMessage }) {
  const endpoint = api + "/" + encodeURIComponent(id);
  const { view, error, history, loadingHistory, refresh } = useConversationFeed(endpoint, account, onRoomChange);
  const profiles = useQuery({ queryKey: ["conversation-bots", account], queryFn: () => listProfiles(), gcTime: 0 });
  const roster = view?.bots || [];
  const bots = (profiles.data || []).filter(bot => !bot.extension_ids?.length && bot.runs_as !== "service");
  const candidates = [...(view?.primary_bot_id ? [{ id: view.primary_bot_id, name: "My bot" }] : []), ...bots];
  const [joining, setJoining] = React.useState("");
  const editBot = (action, bot_id) => command("/bots", { version: view.version, action, bot_id });
  const [draft, setDraft] = React.useState(() => drafts.get(id) || blankDraft);
  const [roomError, setRoomError] = React.useState("");
  const [people, setPeople] = React.useState(false);
  const [recipient, setRecipient] = React.useState("");
  const [jump, setJump] = React.useState(initialMessage || "");
  const opened = React.useRef("");
  const [highlight, setHighlight] = React.useState("");
  const [firstUnread, setFirstUnread] = React.useState(null);
  const pane = React.useRef(null);
  const input = React.useRef(null);
  const seenSent = React.useRef("");
  const queue = outbox.items.filter((item) => item.room === id);
  const messageMap = new Map(view?.messages.map((message) => [message.id, message]));
  const memberName = (member) => view?.members?.find(({ id }) => id === member)?.name || "Former participant";
  const displayName = (member) => member === view?.me ? "You" : memberName(member);
  function botName(id) {
    const member = roster.find(bot => bot.id === id);
    if (id?.startsWith("primary_")) {
      if (id === view?.primary_bot_id) return "My bot";
      return member ? displayName(member.added_by) + "’s bot" : "Primary bot";
    }
    return bots.find(bot => bot.id === id)?.name || view?.requests.find(r => r.bot_id === id)?.bot_name || "Unavailable bot";
  }
  const audienceChanged = !!view && !!draft.text && !!draft.audience && draft.audience !== view.version;

  function write(next) {
    drafts.set(id, next);
    setDraft(next);
  }
  function submit(event) {
    event.preventDefault();
    if (!view || !draft.text.trim() || audienceChanged || queue.length >= 24) return;
    const request = {
      content: draft.text.trim(), client_id: newClientID(), audience_version: view.version,
      reply_to: draft.parent || undefined,
      notify_members: draft.targets.filter((target) => target.startsWith("person:")).map((target) => target.slice(7)),
      ask_bots: draft.targets.filter((target) => target.startsWith("bot:")).map((target) => target.slice(4)),
      replace_request: draft.replace?.id, replace_version: draft.replace?.version,
    };
    outbox.send(id, request);
    write({ ...blankDraft, audience: view.version });
    input.current?.focus();
  }

  React.useEffect(() => {
    if ([401, 403, 404].includes(error?.status)) {
      drafts.delete(id);
      setDraft(blankDraft);
      outbox.dropRoom(id);
    }
  }, [error, drafts, id, outbox.dropRoom]);

  React.useEffect(() => {
    if (view && firstUnread === null) setFirstUnread(view.seen || "0");
  }, [view, firstUnread]);

  React.useEffect(() => {
    if (!view || !jump || loadingHistory) return;
    const row = [...(pane.current?.querySelectorAll("[data-message-id]") || [])].find((node) => node.dataset.messageId === jump);
    if (row) {
      row.scrollIntoView?.({ block: "center" });
      setHighlight(jump);
      opened.current = "";
      setJump("");
    } else if (opened.current !== jump) {
      opened.current = jump;
      void history({ around: jump }, true).then((loaded) => { if (!loaded) setJump(""); });
    } else {
      setJump("");
    }
  }, [view, jump, loadingHistory]);

  React.useEffect(() => {
    const region = pane.current?.querySelector('[role="region"]');
    if (!region || !view) return;
    function seen() {
      if (document.hidden || view.hasNewer || newer(view.head, view.tail) || region.scrollHeight - region.scrollTop - region.clientHeight > 12 ||
          !newer(view.tail, view.seen) || view.tail === seenSent.current) return;
      seenSent.current = view.tail;
      post(endpoint + "/seen", { through: view.tail }, account).then(onRoomChange).catch(() => { seenSent.current = ""; });
    }
    region.addEventListener("scroll", seen);
    return () => region.removeEventListener("scroll", seen);
  }, [view, endpoint, account, onRoomChange]);

  async function command(url, payload) {
    setRoomError("");
    try {
      await post(endpoint + url, payload, account);
    } catch (e) {
      setRoomError(e.message);
    } finally {
      void refresh.current();
      onRoomChange();
    }
  }

  const choices = [
    ...(view?.members || []).filter((member) => member.id !== view.me).map((member) => ({ value: "person:" + member.id, name: member.name })),
    ...candidates.filter(bot => roster.some(b => b.id === bot.id && !b.paused))
      .map(bot => ({ value: "bot:" + bot.id, name: bot.name })),
  ];
  const available = choices.filter((choice) => !draft.targets.includes(choice.value) &&
    (!choice.value.startsWith("bot:") || draft.targets.filter((value) => value.startsWith("bot:")).length < 2));
  const suggestions = draft.text.startsWith("@") && !draft.replace && !draft.text.includes("\n")
    ? available.filter((choice) => choice.name.toLowerCase().startsWith(draft.text.slice(1).toLowerCase())).slice(0, 6) : [];
  function address(value, fromInput = false) {
    if (!value || draft.targets.includes(value)) return;
    write({ ...draft, targets: [...draft.targets, value], text: fromInput ? "" : draft.text, audience: draft.audience || view.version });
    input.current?.focus();
  }
  const requests = Map.groupBy(view?.requests || [], (request) => request.message_id);
  const privateReplies = usePrivateReplies(endpoint, account, error ? null : view);
  const answered = new Set(view?.messages.filter((m) => m.bot_id).map((m) => m.request_id));
  const privateAnswer = (requestID, botID) => privateReplies.has(requestID) &&
    <PrivateAnswer key={requestID} reply={privateReplies.get(requestID)} bot={botName(botID)} endpoint={endpoint} account={account} />;
  const committedKeys = view?.messages.map((row) => row.client_id).filter(Boolean).join(",") || "";
  React.useEffect(() => {
    if (committedKeys) outbox.confirm(committedKeys.split(","));
  }, [committedKeys, outbox.confirm]);
  const queuedRows = queue.filter(({ request }) => !view?.messages.some((m) => m.client_id === request.client_id));
  return <section className="flex min-h-0 min-w-0 flex-1 flex-col">
    <header className="flex items-center gap-3 border-b px-(--gutter) py-3">
      <Link to={path} className="text-sm underline md:hidden">Conversations</Link>
      <h1 className="min-w-0 grow truncate text-base font-semibold">{view?.title || "Conversation"}</h1>
      {view && newer(view.head, view.seen) && <Button variant="ghost" size="sm"
        onClick={() => command("/seen", { through: view.head })}>Mark read</Button>}
      {view && <Button variant="outline" size="sm" onClick={() => setPeople(true)}><Users /> {view.members.length} people · {roster.length} {roster.length === 1 ? "bot" : "bots"}</Button>}
    </header>
    {error && <div role="status" className="border-b px-(--gutter) py-2 text-sm">{view ? "Reconnecting…" : error.message}
      <Button size="sm" variant="ghost" onClick={() => refresh.current(true)}>Refresh</Button>
    </div>}
    {view && <>
      <div ref={pane} className="min-h-0 flex-1">
        <MessageScroller empty={false} compact pending={false}>
          {view.earlier && <Button variant="ghost" disabled={loadingHistory} onClick={() => history({ before: view.messages[0].seq })}>Earlier messages</Button>}
          {view.messages.length === 0 && queuedRows.length === 0 && <p className="py-8 text-center text-sm text-muted-foreground">Start the conversation. Everyone here can read your messages.</p>}
          {view.messages.map((message, index) => {
            const previous = view.messages[index - 1];
            const grouped = previous?.author_id && previous.author_id === message.author_id && previous.bot_id === message.bot_id && !message.reply_to;
            const description = message.bot_id ? botName(message.bot_id) : displayName(message.author_id);
            return <MessageScrollerItem key={message.id} id={message.id}>
              {firstUnread !== null && newer(message.seq, firstUnread) && previous && !newer(previous.seq, firstUnread) &&
                <div className="mb-2 border-t border-brand pt-1 text-xs text-brand">New messages</div>}
              <article className="grid grid-cols-[2.25rem_minmax(0,1fr)] gap-2.5 sm:gap-3">
                <div>
                  {!grouped && message.author_id && <ConversationAvatar name={memberName(message.author_id)} bot={Boolean(message.bot_id)} />}
                </div>
                <div className={highlight === message.id ? "min-w-0 rounded-md bg-muted px-2 py-1" : "min-w-0"}>
                  {!grouped && message.author_id && <div className="flex flex-wrap items-center gap-2 text-sm font-semibold">
                    <span>{message.bot_id && <span className="sr-only">Bot </span>}{description}</span>
                    {message.created_at && <time className={quiet + " font-normal"} dateTime={message.created_at}>
                      {messageTime(message.created_at)}
                    </time>}
                  </div>}
                  {message.reply_to && <button type="button" className={"block max-w-full truncate text-left underline " + quiet}
                    onClick={() => setJump(message.reply_to)}>{messageMap.get(message.reply_to)?.author_id ? "↳ " + messageMap.get(message.reply_to).content : "↳ View original message"}</button>}
                  <div className="whitespace-pre-wrap break-words text-sm leading-relaxed">
                    {message.mentions?.map((member) => <strong className="mr-1 text-brand" key={member}>@{displayName(member)}</strong>)}{message.content}
                  </div>
                  {message.author_id && <Button variant="ghost" size="sm" onClick={() => {
                    write({ ...draft, parent: message.id, replace: null, audience: draft.audience || view.version });
                    input.current?.focus();
                  }}>Reply</Button>}
                  {message.author_id && <WhoCanSee key={view.version} load={signal => fetchJSON(
                    endpoint + "/visibility?" + new URLSearchParams({ message: message.id }), { account, signal }
                  )} />}
                  {message.bot_id && privateAnswer(message.request_id, message.bot_id)}
                  {requests.get(message.id)?.map((request) => privateReplies.has(request.id) && !answered.has(request.id)
                    ? privateAnswer(request.id, request.bot_id) : request.state !== "answered" && <div className="flex flex-wrap items-center gap-2" key={request.id}>
                    <span className={quiet}>{request.bot_name || botName(request.bot_id)} · {states[request.state] || request.state}</span>
                    {pendingRequest(request) && message.author_id === view.me && <>
                      <Button size="sm" variant="ghost" onClick={() => command("/requests/" + request.id + "/stop", { version: request.version })}>Stop</Button>
                      <Button size="sm" variant="ghost" onClick={() => {
                        write({ ...draft, parent: message.id, replace: request, targets: [], audience: draft.audience || view.version });
                        input.current?.focus();
                      }}>Correct request</Button>
                    </>}
                  </div>)}
                </div>
              </article>
            </MessageScrollerItem>;
          })}
          {queuedRows.map((item) => <MessageScrollerItem key={item.request.client_id} id={item.request.client_id}>
            <div className="flex min-w-0 gap-2.5 text-sm sm:gap-3">
              <ConversationAvatar name={memberName(view.me)} />
              <div className="min-w-0">
                <div className="font-semibold">You <span className={quiet}>{item.error ? "Couldn’t send" : item.receipt ? "Sent" : "Sending…"}</span></div>
                <p className="whitespace-pre-wrap break-words">{item.request.content}</p>
                {item.error && <div className={errorStyle}>{item.error.message}
                  <Button size="sm" variant="ghost" onClick={() => outbox.retry(item.request.client_id)}>Retry</Button>
                  {[409, 422, 429].includes(item.error.status) && <Button size="sm" variant="ghost" onClick={() => {
                    if (draft.text) return;
                    outbox.remove(item.request.client_id);
                    write({ ...blankDraft, text: item.request.content, audience: view.version });
                    input.current?.focus();
                  }}>Restore as draft</Button>}
                </div>}
              </div>
            </div>
          </MessageScrollerItem>)}
          {view.hasNewer && <Button variant="ghost" onClick={() => refresh.current(true)}>Jump to latest</Button>}
        </MessageScroller>
      </div>
      <form className="mx-auto grid w-full max-w-3xl gap-2 border-t px-(--gutter) py-3" onSubmit={submit}>
        {roomError && <p role="alert" className={errorStyle}>{roomError}</p>}
        {(draft.replace || draft.targets.some((target) => target.startsWith("bot:"))) &&
          <p className={quiet}>Everyone here sees your question. Only you see private replies.</p>}
        {draft.parent && <div className="flex items-center gap-2 text-xs">
          <span className="min-w-0 grow truncate">{draft.replace ? "Correcting " + (draft.replace.bot_name || botName(draft.replace.bot_id)) + "’s request" : "Replying to " + (messageMap.get(draft.parent)?.content || "a message")}</span>
          <Button variant="ghost" size="icon-sm" aria-label="Clear reply" onClick={() => write({ ...draft, parent: "", replace: null })}><X /></Button>
        </div>}
        {audienceChanged && <div className="text-sm" role="status">The people in this conversation changed.
          <Button variant="ghost" size="sm" onClick={() => write({ ...draft, audience: view.version, targets: [], parent: "", replace: null })}>Review and keep draft</Button>
        </div>}
        <div className="flex items-end gap-2">
          <Textarea aria-label="Message" ref={input} rows={2} value={draft.text} placeholder="Write a message…" className="min-w-0 flex-1"
            onChange={(e) => write({ ...draft, text: e.target.value, audience: draft.audience || view.version })}
            onKeyDown={(e) => {
              if (e.key !== "Enter" || e.shiftKey || e.nativeEvent.isComposing) return;
              if (suggestions.length === 1) { e.preventDefault(); address(suggestions[0].value, true); }
              else submit(e);
            }} />
          <Button aria-label="Send message" size="icon" type="submit" disabled={!draft.text.trim() || audienceChanged || queue.length >= 24}><ArrowUp /></Button>
        </div>
        {suggestions.length > 0 && <div className="flex flex-wrap gap-1" aria-label="Mention suggestions">
          {suggestions.map((choice) => <Button key={choice.value} size="sm" variant="outline" onClick={() => address(choice.value, true)}>
            {choice.value.startsWith("bot:") && <Bot />} @{choice.name}
          </Button>)}
        </div>}
        {!draft.replace && <div className="flex flex-wrap items-center gap-2">
          <Select aria-label="Address message" compact className="max-w-48" value="" onChange={(e) => address(e.target.value)}>
            <option value="">Add a mention</option>
            <optgroup label="Notify a person">{available.filter((choice) => choice.value.startsWith("person:")).map((choice) =>
              <option key={choice.value} value={choice.value}>{choice.name}</option>)}</optgroup>
            <optgroup label="Ask a bot">{available.filter((choice) => choice.value.startsWith("bot:")).map((choice) =>
              <option key={choice.value} value={choice.value}>{choice.name}</option>)}</optgroup>
          </Select>
          {draft.targets.map((target) => <Button type="button" key={target} variant="outline" size="sm" onClick={() =>
            write({ ...draft, targets: draft.targets.filter((value) => value !== target) })}>
            {target.startsWith("bot:") && <Bot />} @{choices.find((choice) => choice.value === target)?.name || "Unavailable"} <X aria-label="Remove" />
          </Button>)}
        </div>}
      </form>
      <Sheet open={people} onOpenChange={setPeople}>
        <SheetContent side="right" className="overflow-y-auto">
          <SheetHeader><SheetTitle>People and bots</SheetTitle><SheetDescription>New participants can read messages sent after they join.</SheetDescription></SheetHeader>
          <ul className="mt-4 divide-y">{view.members.map((member) => <li key={member.id} className="flex items-center justify-between gap-2 py-2 text-sm">
            <span>{displayName(member.id)}</span>
            {view.me === view.owner_id && member.id !== view.me && <Button size="sm" variant="ghost" onClick={() => command("/members", { version: view.version, recipient: member.id, remove: true })}>Remove</Button>}
          </li>)}</ul>
          {view.me === view.owner_id && <form className="mt-4 grid gap-2" onSubmit={(e) => {
            e.preventDefault(); void command("/members", { version: view.version, recipient }); setRecipient("");
          }}>
            <Input value={recipient} onChange={(e) => setRecipient(e.target.value)} aria-label="Teammate email or membership ID" placeholder="Email or membership ID" />
            <Button type="submit" disabled={!recipient.trim()}>Add teammate</Button>
          </form>}
          <section className="mt-6 grid gap-3 border-t pt-4" aria-label="Participating bots">
            <h3 className="text-sm font-semibold">Bots</h3>
            <p className={quiet}>Bots answer when asked. Only you can address your primary bot. Shared replies use data everyone can read. Home and personal notes stay private.</p>
            <ul className="divide-y">{roster.map(bot => <li key={bot.id} className="flex flex-wrap items-center gap-2 py-2 text-sm">
              <span className="min-w-0 grow break-words">{botName(bot.id)}{bot.paused && " · Paused"}</span>
              {(bot.added_by === view.me || view.owner_id === view.me) && <>
                {(!bot.paused || bot.added_by === view.me) && <Button size="sm" variant="ghost" onClick={() => editBot(bot.paused ? "resume" : "pause", bot.id)}>{bot.paused ? "Resume" : "Pause"}</Button>}
                <Button size="sm" variant="ghost" onClick={() => editBot("leave", bot.id)}>Remove</Button>
              </>}
            </li>)}</ul>
            <Select aria-label="Choose a bot" value={joining} onChange={e => setJoining(e.target.value)}>
              <option value="">Choose a bot</option>
              {candidates.filter(bot => !roster.some(b => b.id === bot.id)).map(bot =>
                <option key={bot.id} value={bot.id}>{bot.name}</option>)}
            </Select>
            <Button disabled={!joining} onClick={() => { void editBot("join", joining); setJoining(""); }}>Add bot</Button>
          </section>
          {roomError && <p className={errorStyle} role="alert">{roomError}</p>}
        </SheetContent>
      </Sheet>
    </>}
  </section>;
}

function ConversationWorkspace({ account, identity }) {
  const [params] = useSearchParams();
  const id = params.get("id");
  const navigate = useNavigate();
  const client = useQueryClient();
  const listKey = React.useMemo(() => ["conversations", identity], [identity]);
  const refreshList = React.useCallback(() => client.invalidateQueries({ queryKey: listKey, coalesce: true }), [client, listKey]);
  const list = useQuery({ queryKey: listKey, queryFn: ({signal}) => fetchJSON(api, { account, signal }), refetchInterval: 12000, gcTime: 0 });
  const [creating, setCreating] = React.useState(false);
  const [title, setTitle] = React.useState("");
  const [people, setPeople] = React.useState("");
  const [work, setWork] = React.useState("");
  const [error, setError] = React.useState("");
  const drafts = React.useRef(new Map()).current;
  const [items, setItems] = React.useState([]);
  const scope = React.useRef(null);
  const pumping = React.useRef(false);
  const itemsRef = React.useRef([]);
  React.useEffect(() => {
    scope.current = new AbortController();
    return () => { scope.current.abort(); drafts.clear(); itemsRef.current = []; };
  }, [drafts]);
  const put = React.useCallback((apply) => {
    itemsRef.current = apply(itemsRef.current);
    setItems(itemsRef.current);
  }, []);
  const dropRoom = React.useCallback((room) => put((rows) => rows.filter((item) => item.room !== room)), [put]);
  const confirm = React.useCallback((keys) => put((rows) => rows.filter((item) => !keys.includes(item.request.client_id))), [put]);
  const outbox = {
    items, dropRoom, confirm,
    send: (room, request) => put((rows) => [...rows, { room, request }]),
    retry: (key) => put((rows) => rows.map((item) => item.request.client_id === key ? { ...item, error: null } : item)),
    remove: (key) => put((rows) => rows.filter((item) => item.request.client_id !== key)),
  };
  const sending = items.find((item, index) => !item.error && !item.receipt &&
    !items.slice(0, index).some((prev) => prev.room === item.room && !prev.receipt));
  React.useEffect(() => {
    if (!sending || pumping.current || !scope.current || scope.current.signal.aborted) return;
    const { signal } = scope.current;
    pumping.current = true;
    const endpoint = api + "/" + encodeURIComponent(sending.room) + "/messages";
    fetchJSON(endpoint, { account, signal, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(sending.request) })
      .then((receipt) => ({ receipt })).catch((error) => ({ error })).then((result) => {
        pumping.current = false;
        if (!signal.aborted) {
          put((rows) => rows.map((row) => row === sending ? { ...row, ...result } : row));
          if (result.receipt) void refreshList();
        }
      });
  }, [account, sending, put, refreshList]);

  async function create(e) {
    e.preventDefault();
    setWork("Creating…");
    setError("");
    try {
      const room = await post(api, { title, recipients: people.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean) }, account);
      setCreating(false);
      setTitle("");
      setPeople("");
      await refreshList();
      navigate(href(room.id));
    } catch (e) {
      setError(e.message);
    } finally {
      setWork("");
    }
  }
  return <div className="flex h-[calc(100dvh-var(--chrome-top)-var(--chrome-bottom))] min-h-0 w-full">
    <aside className={(id ? "hidden md:flex " : "flex ") + "min-h-0 w-full flex-col border-r md:w-64 md:shrink-0"}>
      <div className="flex items-center justify-between gap-2 border-b px-(--gutter) py-3">
        <h2 className="font-semibold">Conversations</h2>
        <Button variant="outline" size="icon-sm" aria-label="New conversation" onClick={() => setCreating(true)}><Plus /></Button>
      </div>
      <nav className="min-h-0 flex-1 overflow-y-auto p-2" aria-label="Conversations">
        {list.error && <p className={errorStyle}>{list.error.message}</p>}
        {list.data?.conversations.map((room) => <Link key={room.id} to={href(room.id)} aria-current={id === room.id ? "page" : undefined}
          className={"flex items-center gap-2 rounded-md px-3 py-2 text-sm hover:bg-muted " + (id === room.id ? "bg-muted font-semibold" : "")}>
          <MessagesSquare className="size-4 shrink-0" /><span className="grow truncate">{room.title}</span>
          {newer(room.head, room.seen) && <span className="size-2 shrink-0 rounded-full bg-brand" aria-label="Unread" />}
        </Link>)}
      </nav>
    </aside>
    {id ? <Room key={id} id={id} account={account} drafts={drafts} outbox={outbox} onRoomChange={refreshList} initialMessage={params.get("message")} />
      : <div className="hidden flex-1 items-center justify-center md:flex"><p className="text-sm text-muted-foreground">Choose a conversation or start a new one.</p></div>}
    <Sheet open={creating} onOpenChange={setCreating}>
      <SheetContent side="right" className="overflow-y-auto">
        <SheetHeader><SheetTitle>New conversation</SheetTitle><SheetDescription>Invite the teammates who should be able to read and reply.</SheetDescription></SheetHeader>
        <form className="mt-4 grid gap-3" onSubmit={create}>
          <label className="grid gap-1 text-sm">Title<Input value={title} onChange={(e) => setTitle(e.target.value)} required maxLength={191} /></label>
          <label className="grid gap-1 text-sm">Emails or membership IDs<Textarea rows={3} value={people} onChange={(e) => setPeople(e.target.value)} required placeholder="One per line" /></label>
          {error && <p className={errorStyle} role="alert">{error}</p>}
          <Button type="submit" disabled={!!work || !title.trim() || !people.trim()}>{work || "Start conversation"}</Button>
        </form>
      </SheetContent>
    </Sheet>
  </div>;
}

export default function Conversations() {
  const operator = useOperatorIdentity();
  const identity = operatorIdentityKey(operator);
  if (!operator.accountId) return <p className="p-(--gutter)">Choose an account to open conversations.</p>;
  return <ConversationWorkspace key={identity} account={operator.accountId} identity={identity} />;
}
