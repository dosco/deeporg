import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import { ArrowUp, Bot, ChevronDown, CornerDownLeft, Info, Loader2, MessageSquareText, MessagesSquare, Plus, Repeat, SlidersHorizontal, Sparkles, Square, ThumbsDown, ThumbsUp, Users } from "lucide-react";
import { BrandMark } from "@/components/brand-mark";

import { DataErrorState, LoadingState, StatusPill } from "../components/ui";
import {
  agentStatus,
  askAgentStream,
  cancelRun,
  createProfile,
  createThread,
  fetchThread,
  fetchApproval,
  decideApproval,
  listFeedback,
  sendFeedback,
  followRun,
  listProfiles,
  listThreads,
  markThreadSeen,
  profileHomeThread,
} from "../services/agent";
import { fetchMissionTask } from "../services/mission";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Bubble, BubbleContent } from "@/components/ui/bubble";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { CopyButton, MarkdownContent } from "@/components/ui/markdown-content";
import { Marker } from "@/components/ui/marker";
import { Message, MessageContent } from "@/components/ui/message";
import {
  MessageScroller,
  MessageScrollerButton,
  MessageScrollerContent,
  MessageScrollerItem,
  MessageScrollerProvider,
  MessageScrollerViewport,
} from "@/components/ui/message-scroller";
import { ResizableHandle, ResizablePanel, ResizablePanelGroup } from "@/components/ui/resizable";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { useConsole } from "@/components/Layout/console-context";
import { InRail, useRailSlot } from "@/components/Layout/rail-slot";
import { returnToModelStep, setupState } from "@/services/session";
import { AnswerDisplays } from "./AnswerDisplay";

const initialMessages = [];

const promptStarters = [
  {
    label: "Server status",
    text: "How is the server doing?",
  },
  {
    label: "Security",
    text: "Any security issues?",
  },
  {
    label: "Data",
    text: "What data can I ask about?",
  },
];

const AgentChat = () => {
  const identity = useOperatorIdentity();
  const identityKey = operatorIdentityKey(identity);
  const [searchParams, setSearchParams] = useSearchParams();
  const linkedTaskID = searchParams.get("task_id") || "";
  const threadID = searchParams.get("thread") || "";
  const queryClient = useQueryClient();
  const statusQuery = useQuery({
    queryKey: ["agent-status", identityKey],
    queryFn: agentStatus,
    refetchInterval: 30000,
  });
  const status = statusQuery.data;
  const threadsEnabled = status?.threads_enabled === true;
  const feedbackQuery = useQuery({
    queryKey: ["agent-feedback", identityKey],
    queryFn: listFeedback,
    enabled: threadsEnabled,
    retry: false,
  });
  const ratings = React.useMemo(() => {
    const byMessage = {};
    for (const report of feedbackQuery.data || []) {
      if (report?.message_id && !(report.message_id in byMessage)) {
        byMessage[report.message_id] = report.rating;
      }
    }
    return byMessage;
  }, [feedbackQuery.data]);
  const rateAnswer = React.useCallback(async (messageID, rating, correction) => {
    await sendFeedback(messageID, rating, correction);
    await queryClient.invalidateQueries({ queryKey: ["agent-feedback"] });
  }, [queryClient]);
  const threadsQuery = useQuery({
    queryKey: ["agent-threads", identityKey],
    queryFn: listThreads,
    enabled: threadsEnabled,
  });
  const profilesQuery = useQuery({
    queryKey: ["agent-profiles", identityKey],
    queryFn: listProfiles,
    enabled: threadsEnabled,
  });
  const profiles = React.useMemo(() => profilesQuery.data || [], [profilesQuery.data]);
  const threads = React.useMemo(() => threadsQuery.data || [], [threadsQuery.data]);
  const activeProfile = profileForThread(threads.find((thread) => thread.id === threadID), profiles);
  const [newAgentOpen, setNewAgentOpen] = React.useState(false);
  const [messages, setMessages] = React.useState(initialMessages);
  // After an approval decision the server posts its outcome into the thread;
  // reload so it shows below the card.
  const reloadThread = React.useCallback(async () => {
    if (!threadID) {
      return;
    }
    const thread = await fetchThread(threadID);
    if (thread) {
      setMessages(messagesFromThread(thread));
    }
  }, [threadID]);
  const [activeRunID, setActiveRunID] = React.useState("");
  const [resuming, setResuming] = React.useState(false);
  const [instruction, setInstruction] = React.useState("");
  const [returnTrace, setReturnTrace] = React.useState(false);
  const [maxSteps, setMaxSteps] = React.useState(8);
  const [advancedOpen, setAdvancedOpen] = React.useState(false);
  const [pendingActions, setPendingActions] = React.useState([]);
  // The reply as it streams in; replaced by the final answer when it lands.
  const [streamingText, setStreamingText] = React.useState("");
  const [inspection, setInspection] = React.useState(null);
  const [pinnedTaskID, setPinnedTaskID] = React.useState(linkedTaskID);
  const statusDefaultsApplied = React.useRef(false);
  const pinnedTaskQuery = useQuery({
    queryKey: ["mission", "task", identityKey, pinnedTaskID],
    queryFn: () => fetchMissionTask(pinnedTaskID),
    enabled: Boolean(pinnedTaskID),
  });

  React.useEffect(() => {
    if (status && !statusDefaultsApplied.current) {
      statusDefaultsApplied.current = true;
      if (status.max_steps) {
        setMaxSteps(status.max_steps);
      }
      setReturnTrace(status.return_trace === true);
    }
  }, [status]);

  React.useEffect(() => {
    setPinnedTaskID(linkedTaskID);
  }, [linkedTaskID]);

  // The open thread is the one being read, so its answers never count as
  // unread; the sidebar refreshes to clear its dot.
  const markSeen = React.useCallback(async (id) => {
    if (!id) {
      return;
    }
    try {
      await markThreadSeen(id);
    } catch {
      // Unread state is advisory; a failed mark only leaves the dot on.
    }
    void queryClient.invalidateQueries({ queryKey: ["agent-threads"] });
  }, [queryClient]);

  // A thread in the URL is loaded from the store; a run still active on it
  // (a reload mid-answer, or a run started elsewhere) is followed to its end.
  const skipNextThreadLoad = React.useRef(false);
  React.useEffect(() => {
    if (!threadsEnabled || !threadID) {
      return undefined;
    }
    if (skipNextThreadLoad.current) {
      skipNextThreadLoad.current = false;
      return undefined;
    }
    let cancelled = false;
    async function load() {
      const thread = await fetchThread(threadID);
      if (cancelled || !thread) {
        return;
      }
      setMessages(messagesFromThread(thread));
      if (thread.unread) {
        void markSeen(threadID);
      }
      if (thread.active_run_id) {
        setActiveRunID(thread.active_run_id);
        setResuming(true);
        setPendingActions([]);
        try {
          await followRun(thread.active_run_id, {
            onAction: (action) => !cancelled && setPendingActions((current) => [...current, action]),
          });
        } catch {
          // A lost run ends without a result; the reload below shows why.
        }
        if (cancelled) {
          return;
        }
        setResuming(false);
        setActiveRunID("");
        setPendingActions([]);
        const finished = await fetchThread(threadID);
        if (!cancelled && finished) {
          setMessages(messagesFromThread(finished));
        }
        await markSeen(threadID);
      }
    }
    void load().catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [threadID, threadsEnabled, queryClient, markSeen]);

  const mutation = useMutation({
    mutationFn: (vars) =>
      askAgentStream(vars, {
        onAction: (action) => setPendingActions((current) => [...current, action]),
        onRun: (run) => setActiveRunID(run?.run_id || ""),
        onDelta: (delta) => setStreamingText((current) => (delta?.reset ? "" : current) + (delta?.text || "")),
      }),
  });

  const ready = status?.ready === true;
  const pending = mutation.isPending || resuming;
  const inputDisabled = !ready || pending;
  const canSubmit = ready && !pending && instruction.trim().length > 0;

  function selectThread(nextID) {
    const next = new URLSearchParams(searchParams);
    if (nextID) {
      next.set("thread", nextID);
    } else {
      next.delete("thread");
    }
    setSearchParams(next, { replace: false });
    if (!nextID) {
      setMessages(initialMessages);
    }
  }

  // Opening an agent opens its home thread, created on first use.
  async function selectProfile(profile) {
    try {
      const thread = await profileHomeThread(profile.id);
      if (thread?.id) {
        selectThread(thread.id);
        void queryClient.invalidateQueries({ queryKey: ["agent-threads"] });
      }
    } catch {
      // The thread list stays as it was; the agent can be opened again.
    }
  }

  async function addAgent(input) {
    const profile = await createProfile(input);
    await queryClient.invalidateQueries({ queryKey: ["agent-profiles"] });
    setNewAgentOpen(false);
    if (profile?.id) {
      await selectProfile(profile);
    }
  }

  async function stopRun() {
    if (!activeRunID) {
      return;
    }
    try {
      await cancelRun(activeRunID);
    } catch {
      // The run may have just finished; its result arrives on the stream.
    }
  }

  async function submitInstruction(override) {
    const text = (typeof override === "string" ? override : instruction).trim();
    if (!text || !ready || mutation.isPending) {
      return;
    }

    setInstruction("");
    // Prior turns become the request history so follow-ups and clarification
    // answers keep their conversation context (the agent still re-discovers
    // its own evidence every run). A thread carries its own stored history.
    const history = threadsEnabled ? [] : historyFromMessages(messages);
    let currentThreadID = threadID;
    if (threadsEnabled && !currentThreadID) {
      try {
        const thread = await createThread();
        currentThreadID = thread?.id || "";
        if (currentThreadID) {
          // The new thread's messages are already on screen.
          skipNextThreadLoad.current = true;
          selectThread(currentThreadID);
        }
      } catch {
        currentThreadID = "";
      }
    }
    const userMessage = {
      id: messageID(),
      role: "user",
      content: text,
    };
    setMessages((current) => [...current, userMessage]);
    setPendingActions([]);
    setStreamingText("");

    try {
      const response = await mutation.mutateAsync({
        instruction: text,
        max_steps: Number(maxSteps) || undefined,
        return_trace: returnTrace,
        history: history.length ? history : undefined,
        task_id: pinnedTaskID || undefined,
        thread_id: currentThreadID || undefined,
      });
      setMessages((current) => [
        ...current,
        {
          id: messageID(),
          role: "assistant",
          content: displayAnswer(response),
          response,
          status: response.status || "answered",
        },
      ]);
    } catch (error) {
      setMessages((current) => [
        ...current,
        {
          id: messageID(),
          role: "assistant",
          status: "error",
          content: error.message || "The agent request failed.",
          response: {
            status: "error",
            errors: error.errors?.length ? error.errors : [{ message: error.message }],
          },
        },
      ]);
    } finally {
      setPendingActions([]);
      setStreamingText("");
      setActiveRunID("");
      if (threadsEnabled && currentThreadID) {
        // Reload the stored messages so the answer carries its server id,
        // which rating it needs.
        const stored = await fetchThread(currentThreadID).catch(() => null);
        if (stored?.messages?.length) {
          setMessages(messagesFromThread(stored));
        }
      }
      if (threadsEnabled) {
        // The answer arrived on screen, so the thread is already read.
        await markSeen(currentThreadID);
      }
    }
  }

  function handleSubmit(event) {
    event.preventDefault();
    void submitInstruction();
  }

  // Enter sends and Shift+Enter starts a new line, as in most chat apps.
  // Cmd/Ctrl+Enter still sends, and Enter while an IME is composing does not.
  function handleInstructionKeyDown(event) {
    if (event.key !== "Enter" || event.nativeEvent?.isComposing) {
      return;
    }
    if (event.metaKey || event.ctrlKey || !event.shiftKey) {
      event.preventDefault();
      void submitInstruction();
    }
  }

  function pinTask(taskID) {
    if (!taskID) {
      return;
    }
    setPinnedTaskID(taskID);
    const next = new URLSearchParams(searchParams);
    next.set("task_id", taskID);
    setSearchParams(next, { replace: true });
  }

  function clearPinnedTask() {
    setPinnedTaskID("");
    const next = new URLSearchParams(searchParams);
    next.delete("task_id");
    setSearchParams(next, { replace: true });
  }

  const railSlot = useRailSlot();
  const [chatsOpen, setChatsOpen] = React.useState(false);
  const threadList = (
    <ThreadList
      threads={threads}
      profiles={profiles}
      activeID={threadID}
      onSelect={(id) => { selectThread(id); setChatsOpen(false); }}
      onSelectProfile={(profile) => { void selectProfile(profile); setChatsOpen(false); }}
      onNewAgent={() => { setChatsOpen(false); setNewAgentOpen(true); }}
      disabled={pending}
    />
  );

  const providerLabel = [status?.provider, status?.model].filter(Boolean).join(" / ") || "provider pending";
  const desktop = useDesktopLayout();

  const chatSurface = (
    <div className="grid h-full min-h-0 min-w-0 grid-cols-[minmax(0,1fr)] grid-rows-[minmax(0,1fr)_auto]">
      <MessageScrollerProvider>
        <MessageScroller className="min-h-0">
          <MessageScrollerViewport>
            <MessageScrollerContent className="mx-auto w-full max-w-3xl px-4 py-8 sm:px-6">
              {messages.length === 0 ? (
                <MessageScrollerItem scrollAnchor>
                  <EmptyAgentState ready={ready} starters={status?.starters} onSelectPrompt={(text) => void submitInstruction(text)} />
                </MessageScrollerItem>
              ) : (
                messages.map((message, index) => (
                  <MessageScrollerItem key={message.id} scrollAnchor={index === messages.length - 1 && !pending}>
                    <ChatMessage message={message} onPinTask={pinTask} onInspect={setInspection} onApprovalDecided={reloadThread}
                      rating={message.serverID ? ratings[message.serverID] : undefined} onRate={threadsEnabled ? rateAnswer : undefined} />
                  </MessageScrollerItem>
                ))
              )}
              {pending && (
                <MessageScrollerItem scrollAnchor>
                  <ThinkingMessage actions={pendingActions} text={streamingText} />
                </MessageScrollerItem>
              )}
            </MessageScrollerContent>
          </MessageScrollerViewport>
          <MessageScrollerButton />
        </MessageScroller>
      </MessageScrollerProvider>

      <form className="min-w-0 px-3 pb-4 pt-2 sm:px-6 sm:pb-6" onSubmit={handleSubmit}>
        <div className="mx-auto grid w-full min-w-0 max-w-3xl gap-2.5">
          {!ready && <AgentDisabledAlert status={status} />}
          {pinnedTaskID && (
            <PinnedTask taskID={pinnedTaskID} task={pinnedTaskQuery.data} isLoading={pinnedTaskQuery.isLoading} onClear={clearPinnedTask} />
          )}
          <div className="min-w-0 overflow-hidden rounded-lg bg-card/85 shadow-[0_0_0_1px_var(--border)] backdrop-blur-xl transition-shadow focus-within:shadow-[0_0_0_1px_var(--glow-edge)]">
            <Textarea
              value={instruction}
              onChange={(event) => setInstruction(event.target.value)}
              onKeyDown={handleInstructionKeyDown}
              placeholder={ready ? "Ask a question" : "The agent is off"}
              disabled={inputDisabled}
              rows={2}
              className="min-h-20 resize-none border-0 bg-transparent px-4 py-3 shadow-none focus-visible:bg-transparent focus-visible:ring-0"
            />
            <div className="flex flex-wrap items-center justify-between gap-3 px-2.5 pb-2.5">
              <div className="flex min-w-0 items-center gap-1">
                <Button type="button" variant="ghost" size="sm" className="text-muted-foreground" aria-expanded={advancedOpen} onClick={() => setAdvancedOpen((open) => !open)} disabled={inputDisabled}>
                  <SlidersHorizontal aria-hidden="true" />
                  Run settings
                </Button>
                {returnTrace && <Badge variant="muted">Trace</Badge>}
              </div>
              <div className="flex items-center gap-3">
              {!pending && <span aria-hidden="true" className="hidden items-center gap-1 font-mono text-[0.6875rem] text-muted-foreground sm:flex"><CornerDownLeft className="size-3" />send<span className="opacity-60">· ⇧↵ new line</span></span>}
              {pending && activeRunID ? (
                <Button type="button" size="icon" variant="secondary" className="rounded-full" onClick={() => void stopRun()} aria-label="Stop the run">
                  <Square aria-hidden="true" />
                </Button>
              ) : (
                <Button type="submit" size="icon" className="rounded-full" disabled={!canSubmit} aria-label="Send message">
                  <ArrowUp aria-hidden="true" className="!size-[1.125rem]" strokeWidth={2.5} />
                </Button>
              )}
              </div>
            </div>
          </div>
          {advancedOpen && (
            <div className="flex flex-wrap items-end justify-between gap-3 rounded-md bg-accent px-3 py-2.5">
              <label className="flex items-center gap-2 text-sm"><span className="font-medium">Steps</span><Input type="number" min="1" max="24" value={maxSteps} onChange={(event) => setMaxSteps(event.target.value)} className="h-8 w-20 bg-background" disabled={inputDisabled} /></label>
              <label className="flex h-8 items-center gap-2 text-sm font-medium"><Checkbox checked={returnTrace} onCheckedChange={(checked) => setReturnTrace(checked === true)} disabled={inputDisabled} />Return trace</label>
            </div>
          )}
        </div>
      </form>
    </div>
  );

  return (
    <div className="h-[calc(100dvh-var(--chrome-top)-var(--chrome-bottom))] min-h-[38rem] overflow-hidden">
      {statusQuery.isPending && !statusQuery.error ? (
        <div className="p-6"><LoadingState /></div>
      ) : statusQuery.error || !status ? (
        <div className="p-6"><DataErrorState error={statusQuery.error || { kind: "unavailable" }} permissionMessage="Sign in to use the agent." unavailableMessage="Couldn't reach the agent." /></div>
      ) : (
        <div className="grid h-full min-h-0 min-w-0 grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)]">
          <div className="flex min-h-16 items-center justify-between gap-4 px-4 py-2 sm:px-6">
            <div className="flex min-w-0 items-center gap-3">
              <span aria-hidden="true" className="tone-tile">{activeProfile ? <Users className="size-[1.125rem]" /> : <Bot className="size-[1.125rem]" />}</span>
              <div className="min-w-0 overflow-hidden"><div className="flex items-center gap-2"><h1 className="truncate text-[0.9375rem] font-bold tracking-tight">{activeProfile?.name || "Agent"}</h1><StatusPill status={ready ? "ready" : status?.status || "pending"} /></div></div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              {threadsEnabled && !railSlot && (
                <Sheet open={chatsOpen} onOpenChange={setChatsOpen}>
                  <SheetTrigger asChild>
                    <Button type="button" variant="ghost" size="sm" aria-label="Chats" title="Chats">
                      <MessagesSquare aria-hidden="true" />
                      <span className="hidden sm:inline">Chats</span>
                    </Button>
                  </SheetTrigger>
                  <SheetContent side="left" className="grid w-[min(88vw,20rem)] grid-rows-[minmax(0,1fr)] p-5 sm:w-80">
                    <SheetHeader className="sr-only">
                      <SheetTitle>Chats</SheetTitle>
                      <SheetDescription className="sr-only">Your conversations with the agent</SheetDescription>
                    </SheetHeader>
                    {threadList}
                  </SheetContent>
                </Sheet>
              )}
              {threadsEnabled && (
                <Button type="button" variant="ghost" size="sm" onClick={() => selectThread("")} disabled={pending} aria-label="New chat" title="New chat">
                  <Plus aria-hidden="true" />
                  <span className="hidden sm:inline">New chat</span>
                </Button>
              )}
              <span className="hidden max-w-56 truncate font-mono text-[0.6875rem] text-muted-foreground md:inline" title={providerLabel}>{providerLabel}</span>
              <AgentStatusAction status={status} />
            </div>
          </div>
          <div className="min-h-0 min-w-0 overflow-hidden">
            {threadsEnabled && railSlot && <InRail>{threadList}</InRail>}
            {inspection && desktop ? (
              <ResizablePanelGroup orientation="horizontal" className="h-full">
                <ResizablePanel defaultSize="65%" minSize="42%">{chatSurface}</ResizablePanel>
                <ResizableHandle withHandle />
                <ResizablePanel defaultSize="35%" minSize="24%" maxSize="52%"><AgentInspector inspection={inspection} onClose={() => setInspection(null)} /></ResizablePanel>
              </ResizablePanelGroup>
            ) : chatSurface}
            {threadsEnabled && <NewAgentDialog open={newAgentOpen} onOpenChange={setNewAgentOpen} onCreate={addAgent} />}
            {!desktop && <Sheet open={Boolean(inspection)} onOpenChange={(open) => !open && setInspection(null)}><SheetContent side="right" className="w-[min(96vw,42rem)] p-0 sm:w-[42rem]">{inspection && <AgentInspector inspection={inspection} onClose={() => setInspection(null)} compact />}</SheetContent></Sheet>}
          </div>
        </div>
      )}
    </div>
  );
};

// groupThreadsByAgent files threads under the agent profile they belong to.
// Plain chats (and threads whose profile the caller can no longer see) come
// first; every agent is listed even before its home thread exists.
export function groupThreadsByAgent(threads = [], profiles = []) {
  const known = new Set(profiles.map((profile) => profile.id));
  const groups = [{ profile: null, threads: [] }, ...profiles.map((profile) => ({ profile, threads: [] }))];
  const byProfile = new Map(groups.slice(1).map((group) => [group.profile.id, group]));
  for (const thread of threads) {
    const group = known.has(thread.profile) ? byProfile.get(thread.profile) : groups[0];
    group.threads.push(thread);
  }
  return groups.map((group) => ({ ...group, unread: group.threads.some((thread) => thread.unread) }));
}

function profileForThread(thread, profiles) {
  if (!thread?.profile) {
    return null;
  }
  return profiles.find((profile) => profile.id === thread.profile) || null;
}

// Threads that routines and watches post to are kept apart from the chats a
// person started, so a busy routine never buries a conversation.
function isRoutineThread(thread) {
  return thread?.channel === "watch";
}

const ROUTINE_PREVIEW = 4;

export function ThreadList({ threads, profiles = [], activeID, onSelect, onSelectProfile, onNewAgent, disabled }) {
  const groups = groupThreadsByAgent(threads, profiles);
  const [chats, ...agents] = groups;
  const personal = chats.threads.filter((thread) => !isRoutineThread(thread));
  const routines = chats.threads.filter(isRoutineThread);
  const [showAllRoutines, setShowAllRoutines] = React.useState(false);
  const routineUnread = routines.filter((thread) => thread.unread).length;
  // The open routine thread stays in view even when the list is folded.
  const activeIndex = routines.findIndex((thread) => thread.id === activeID);
  const visibleRoutines = showAllRoutines || routines.length <= ROUTINE_PREVIEW + 1
    ? routines
    : routines.filter((thread, index) => index < ROUTINE_PREVIEW || index === activeIndex);
  return (
    <nav aria-label="Conversations" className="grid min-h-0 grid-cols-[minmax(0,1fr)] content-start gap-6 overflow-y-auto overflow-x-hidden">
      <section aria-label="Chats" className="grid grid-cols-[minmax(0,1fr)] gap-0.5">
        <h2 className="hud-label px-1.5 pt-1">Chats</h2>
        {personal.length === 0 ? (
          <p className="px-1.5 py-1 text-xs text-muted-foreground">None yet</p>
        ) : (
          <ThreadItems threads={personal} activeID={activeID} onSelect={onSelect} disabled={disabled} />
        )}
      </section>
      {routines.length > 0 && (
        <section aria-label="From routines" className="grid grid-cols-[minmax(0,1fr)] gap-0.5">
          <h2 className="hud-label flex items-center gap-1.5 px-1.5 pt-1">
            <Repeat aria-hidden="true" className="size-3" />
            From routines
            <span className="ml-auto font-normal normal-case tracking-normal">{routineUnread > 0 ? `${routineUnread} unread` : routines.length}</span>
          </h2>
          <ThreadItems threads={visibleRoutines} activeID={activeID} onSelect={onSelect} disabled={disabled} routine />
          {visibleRoutines.length < routines.length && (
            <button type="button" onClick={() => setShowAllRoutines(true)} className="flex items-center gap-1.5 px-1.5 py-1.5 text-left text-xs font-medium text-muted-foreground transition-colors hover:text-foreground">
              <ChevronDown aria-hidden="true" className="size-3.5" />
              Show {routines.length - visibleRoutines.length} more
            </button>
          )}
        </section>
      )}
      <section aria-label="Agents" className="grid grid-cols-[minmax(0,1fr)] gap-0.5">
        <div className="flex items-center justify-between gap-2 px-1.5 pt-1">
          <h2 className="hud-label">Agents</h2>
          {onNewAgent && (
            <Button type="button" variant="ghost" size="icon-xs" className="text-muted-foreground" onClick={onNewAgent} disabled={disabled} aria-label="New agent" title="New agent">
              <Plus aria-hidden="true" />
            </Button>
          )}
        </div>
        {agents.map((group, index) => (
          <div key={group.profile.id} className="grid gap-0.5">
            <button
              type="button"
              disabled={disabled}
              onClick={() => onSelectProfile?.(group.profile)}
              aria-current={group.threads.some((thread) => thread.id === activeID) ? "true" : undefined}
              data-tone={["blue", "teal", "amber", "violet"][index % 4]}
              className={cn(
                "flex w-full items-center gap-2.5 px-1.5 py-1.5 text-left text-sm font-medium text-muted-foreground transition-colors hover:text-foreground disabled:opacity-60 aria-[current=true]:text-foreground",
                group.threads.length === 1 && group.threads[0].id === activeID && "font-bold",
              )}
            >
              <span aria-hidden="true" className="tone-tile w-4 text-xs font-bold">{group.profile.name.slice(0, 1).toUpperCase()}</span>
              <span className="min-w-0 flex-1 truncate">{group.profile.name}</span>
              {!group.profile.mine && <span className="shrink-0 text-xs font-normal text-muted-foreground">team</span>}
              {group.unread && <UnreadDot />}
            </button>
            {group.threads.length > 1 && (
              <ThreadItems threads={group.threads} activeID={activeID} onSelect={onSelect} disabled={disabled} nested />
            )}
          </div>
        ))}
      </section>
    </nav>
  );
}

function ThreadItems({ threads, activeID, onSelect, disabled, nested = false, routine = false }) {
  return (
    <ul className={cn("grid grid-cols-[minmax(0,1fr)] gap-0.5", nested && "ml-3")}>
      {threads.map((thread) => (
        <li key={thread.id}>
          <button
            type="button"
            disabled={disabled}
            onClick={() => onSelect(thread.id)}
            aria-current={thread.id === activeID ? "page" : undefined}
            title={thread.title || undefined}
            className={cn(
              "flex w-full items-center gap-2 px-1.5 py-1.5 text-left text-sm text-muted-foreground transition-colors hover:text-foreground disabled:opacity-60",
              thread.id === activeID && "font-semibold text-foreground shadow-[inset_2px_0_0_var(--tone,var(--brand))]",
              thread.unread && "text-foreground",
            )}
          >
            <span className="min-w-0 flex-1 truncate">{threadLabel(thread, routine)}</span>
            {thread.active_run_id && <Loader2 aria-label="Running" className="size-3.5 shrink-0 animate-spin text-brand" />}
            {thread.unread && <UnreadDot />}
          </button>
        </li>
      ))}
    </ul>
  );
}

// threadLabel drops the "Watch:" prefix inside the routines group, where it
// only repeats the heading.
function threadLabel(thread, routine) {
  const title = thread.title || "New conversation";
  return routine ? title.replace(/^Watch:\s*/, "") : title;
}

function UnreadDot() {
  return <span role="status" aria-label="Unread" className="size-2 shrink-0 rounded-full bg-brand shadow-[0_0_8px_var(--glow-edge)]" />;
}

function NewAgentDialog({ open, onOpenChange, onCreate }) {
  const [name, setName] = React.useState("");
  const [instructions, setInstructions] = React.useState("");
  const [error, setError] = React.useState("");
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (open) {
      setName("");
      setInstructions("");
      setError("");
    }
  }, [open]);

  async function handleSubmit(event) {
    event.preventDefault();
    if (!name.trim() || saving) {
      return;
    }
    setSaving(true);
    setError("");
    try {
      await onCreate({ name: name.trim(), instructions: instructions.trim() });
    } catch (err) {
      setError(err?.message || "The agent could not be created.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="grid w-[min(92vw,28rem)] content-start gap-5 sm:w-[28rem]">
        <SheetHeader className="pr-8">
          <SheetTitle>New agent</SheetTitle>
          <SheetDescription>Keeps its own chat and follows your instructions. It sees only what you can see.</SheetDescription>
        </SheetHeader>
        <form className="grid gap-4" onSubmit={handleSubmit}>
          <label className="grid gap-1.5 text-sm">
            <span className="font-medium">Name</span>
            <Input value={name} onChange={(event) => setName(event.target.value)} maxLength={80} placeholder="Finance" required />
          </label>
          <label className="grid gap-1.5 text-sm">
            <span className="font-medium">Instructions</span>
            <Textarea
              value={instructions}
              onChange={(event) => setInstructions(event.target.value)}
              maxLength={2048}
              rows={6}
              placeholder="Focus on revenue and margin. Report amounts in EUR and compare against the prior month."
            />
            <span className="text-xs text-muted-foreground">{instructions.length} / 2048</span>
          </label>
          {error && <p className="text-sm text-destructive">{error}</p>}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>Cancel</Button>
            <Button type="submit" disabled={!name.trim() || saving}>Create agent</Button>
          </div>
        </form>
      </SheetContent>
    </Sheet>
  );
}

// messagesFromThread maps stored thread messages onto chat messages.
function messagesFromThread(thread) {
  return (thread?.messages || []).map((message) => ({
    id: message.id,
    // Only stored messages can be rated: feedback names the server's id.
    serverID: message.id,
    role: message.role,
    content: message.role === "assistant" && message.response ? displayAnswer(message.response) || message.content : message.content,
    status: message.status || undefined,
    response: message.response,
  }));
}

export function AgentInspector({ inspection, onClose, compact = false }) {
  const response = inspection?.response || {};
  const delegations = responseDelegations(response);
  const payloads = React.useMemo(() => [
    { id: "data", label: "Data", value: response.data },
    { id: "display", label: "Display", value: response.display },
    { id: "questions", label: "Questions", value: delegations },
    // The caller's saved skills and memories that shaped this answer.
    { id: "skills", label: "Skills", value: response.skills },
    { id: "memories", label: "Memories", value: response.memories },
    // Where each figure in the answer came from; one with no source is unverified.
    { id: "figures", label: "Figures", value: response.figures },
    { id: "evidence", label: "Evidence", value: response.evidence },
    { id: "actions", label: "Actions", value: response.actions },
    { id: "next", label: "Next", value: response.next },
    { id: "usage", label: "Usage", value: response.usage },
    { id: "trace", label: "Trace", value: response.trace },
    { id: "errors", label: "Errors", value: response.errors },
  ].filter((item) => hasValue(item.value)), [response, delegations]);
  const preferred = payloads.some((item) => item.id === inspection?.tab) ? inspection.tab : payloads[0]?.id;
  const [tab, setTab] = React.useState(preferred || "data");

  React.useEffect(() => {
    setTab(preferred || "data");
  }, [inspection, preferred]);

  const selected = payloads.find((item) => item.id === tab) || payloads[0];
  return (
    <aside className="grid h-full min-h-0 min-w-0 grid-cols-[minmax(0,1fr)] grid-rows-[auto_auto_minmax(0,1fr)] bg-background" aria-label="Agent result inspector">
      <div className={cn("flex items-start justify-between gap-4 px-4 py-4", compact && "pr-12")}>
        <div className="min-w-0">
          <h2 className="truncate text-base font-semibold">{inspection?.title || "Run details"}</h2>
          {response.trace_id && <p className="mt-1 truncate font-mono text-xs text-muted-foreground">{response.trace_id}</p>}
        </div>
        {!compact && <Button type="button" variant="ghost" size="sm" onClick={onClose} aria-label="Close inspector">Close</Button>}
      </div>
      {payloads.length > 0 && (
        <Tabs value={tab} onValueChange={setTab} className="px-3 pb-2">
          <TabsList className="scrollbar-none h-auto max-w-full justify-start overflow-x-auto border-0 bg-transparent p-0 shadow-none">
            {payloads.map((item) => <TabsTrigger key={item.id} value={item.id} className="shrink-0">{item.label}<span className="font-mono text-[0.625rem] font-normal text-muted-foreground">{payloadSummary(item.value)}</span></TabsTrigger>)}
          </TabsList>
        </Tabs>
      )}
      <div className="min-h-0 overflow-auto p-4">
        {selected ? (
          selected.id === "actions" && Array.isArray(selected.value) ? (
            <ol className="grid gap-4">
              {groupActionsByDelegate(selected.value, delegations).map((entry, index) => entry.kind === "question" ? (
                <li key={`question-${entry.delegate}`} className="grid gap-2">
                  <div className="flex items-start justify-between gap-3"><span className="min-w-0 break-words text-sm font-medium">{entry.question || `Question ${entry.delegate}`}</span><StatusPill status={entry.status} /></div>
                  {entry.actions.length > 0 && (
                    <ol className="grid gap-3 pl-3">
                      {entry.actions.map((action, actionIndex) => <InspectorAction key={`${entry.delegate}-${action?.index ?? actionIndex}-${action?.tool || "action"}`} action={action} index={actionIndex} />)}
                    </ol>
                  )}
                </li>
              ) : (
                <InspectorAction key={`${entry.action?.index ?? index}-${entry.action?.tool || "action"}`} action={entry.action} index={index} />
              ))}
            </ol>
          ) : selected.id === "questions" ? (
            <ol className="grid gap-4">
              {selected.value.map((delegation, index) => (
                <li key={`delegation-${index}`} className="grid gap-2">
                  <div className="flex items-start justify-between gap-3"><span className="min-w-0 break-words text-sm font-medium">{delegation?.question || `Question ${index + 1}`}</span><StatusPill status={delegation?.status || "unknown"} /></div>
                  {hasValue(delegation?.answer) && <MarkdownContent value={String(delegation.answer)} className="text-sm" />}
                  {hasValue(delegation?.data) && <pre className="overflow-auto whitespace-pre-wrap break-words rounded-md bg-accent p-3 text-xs leading-5"><code>{JSON.stringify(delegation.data, null, 2)}</code></pre>}
                </li>
              ))}
            </ol>
          ) : (
            <pre className="min-h-full overflow-auto whitespace-pre-wrap break-words rounded-md bg-accent p-4 text-xs leading-5 text-foreground"><code>{JSON.stringify(selected.value, null, 2)}</code></pre>
          )
        ) : <p className="text-sm text-muted-foreground">Nothing to show.</p>}
      </div>
    </aside>
  );
}

function InspectorAction({ action, index, className }) {
  return (
    <li className={cn("grid gap-1", className)}>
      <div className="flex items-center justify-between gap-3"><span className="font-mono text-sm font-medium">{action?.tool || `Action ${index + 1}`}</span><StatusPill status={action?.status || "completed"} /></div>
      {action?.args && <pre className="overflow-auto whitespace-pre-wrap break-words rounded-md bg-accent p-3 text-xs leading-5"><code>{JSON.stringify(action.args, null, 2)}</code></pre>}
    </li>
  );
}

function useDesktopLayout() {
  const [desktop, setDesktop] = React.useState(() => window.matchMedia("(min-width: 1024px)").matches);
  React.useEffect(() => {
    const media = window.matchMedia("(min-width: 1024px)");
    const onChange = (event) => setDesktop(event.matches);
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, []);
  return desktop;
}

// starterPrompts prefers the questions the server drew from the connected
// tables. A server with no tables to ask about gets the general ones.
export function starterPrompts(starters) {
  const fromTables = (starters || []).filter((text) => typeof text === "string" && text.trim() !== "");
  return fromTables.length > 0 ? fromTables.map((text) => ({ label: text, text })) : promptStarters;
}

function EmptyAgentState({ ready, starters, onSelectPrompt }) {
  return (
    <div className="flex min-h-[18rem] items-center justify-center p-4 md:min-h-[28rem] md:p-6">
      <div className="grid w-full max-w-2xl justify-items-center gap-6 text-center md:gap-8">
        <div className="grid justify-items-center gap-4">
          <BrandMark large className="mb-3" />
          <h2 className="font-display text-[2rem] leading-tight md:text-[2.75rem]">
            {ready ? "Ask about your data" : "The agent is off"}
          </h2>
          {ready && <p className="max-w-md text-[0.9375rem] leading-6 text-muted-foreground">It writes the query, your database runs it, and you get the answer with the work shown.</p>}
        </div>
        <div className="grid w-full gap-0.5 text-left">
          {starterPrompts(starters).map((prompt, index) => {
            const tones = ["warm", "blue", "amber", "teal"];
            return (
              <button
                type="button"
                key={prompt.label}
                data-tone={tones[index % tones.length]}
                disabled={!ready}
                onClick={() => onSelectPrompt(prompt.text)}
                className="group flex w-full items-center gap-3 px-3 py-2.5 text-left text-[0.9375rem] text-muted-foreground transition-colors hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50"
              >
                <span aria-hidden="true" className="tone-tile">
                  {index === 0 ? <Sparkles className="size-4" /> : <MessageSquareText className="size-4" />}
                </span>
                <span className="min-w-0">{prompt.text}</span>
              </button>
            );
          })}
        </div>
      </div>
    </div>
  );
}

export function ThinkingMessage({ actions = [], text = "" }) {
  const entries = groupActionsByDelegate(actions);
  return (
    <Message role="assistant">
      <MessageContent>
        <Marker status="loading" label={text ? "writing" : "working"} />
        {entries.length > 0 && (
        <Bubble variant="muted" className="w-fit max-w-full">
          <BubbleContent>
            <ol className="grid gap-1 font-mono text-xs text-muted-foreground">
              {entries.map((entry) => entry.kind === "question" ? (
                <li key={`question-${entry.delegate}`} className="grid gap-1">
                  <div className="flex items-start gap-2 font-sans text-foreground">
                    <QuestionStatusIcon status={entry.status} />
                    <span className="min-w-0 break-words">{entry.question || `Question ${entry.delegate}`}</span>
                  </div>
                  {entry.status === "error" && entry.error && <p className="ml-5 font-sans text-destructive">{entry.error}</p>}
                  {entry.actions.length > 0 && (
                    <ol className="ml-4 grid gap-1">
                      {entry.actions.map((action) => <TrailAction key={`${entry.delegate}-${action.index}-${action.tool}`} action={action} />)}
                    </ol>
                  )}
                </li>
              ) : (
                <TrailAction key={`${entry.action.index}-${entry.action.tool}`} action={entry.action} />
              ))}
            </ol>
          </BubbleContent>
        </Bubble>
        )}
        {text && (
          <Bubble variant="ghost" align="start" className="max-w-full overflow-hidden" aria-label="Reply so far">
            <BubbleContent>
              <MarkdownContent value={text} />
            </BubbleContent>
          </Bubble>
        )}
      </MessageContent>
    </Message>
  );
}

function TrailAction({ action }) {
  return (
    <li className={cn("truncate", action.status === "error" && "text-destructive")}>{actionLabel(action)}</li>
  );
}

function QuestionStatusIcon({ status }) {
  if (questionRunning(status)) {
    return <Loader2 className="mt-0.5 size-3.5 shrink-0 animate-spin text-muted-foreground" aria-label="Running" role="img" />;
  }
  if (questionFailed(status)) {
    return <span className="mt-[0.45rem] size-1.5 shrink-0 bg-destructive" aria-label="Failed" role="img" />;
  }
  return <span className="mt-[0.45rem] size-1.5 shrink-0 bg-success" aria-label="Done" role="img" />;
}

function questionRunning(status) {
  return !status || status === "running" || status === "pending";
}

function questionFailed(status) {
  return status === "error" || status === "failed" || status === "blocked";
}

// isDelegationAction reports the lead's own record of a delegated question: one
// ask_graphjin action per question (running, then done or error). The worker's
// actions for that question carry the same delegate index.
function isDelegationAction(action) {
  return action?.delegate != null && action.source === "lead" && action.tool === "ask_graphjin";
}

// groupActionsByDelegate folds actions carrying a delegate index under the
// question they answer. Questions run in parallel, so their events interleave;
// the questions sit together where the first delegated action arrived, ordered
// by delegate index. Actions without a delegate pass through unchanged, so a
// plain run yields one entry per action. A response's data.delegations fill in
// the question and final status.
export function groupActionsByDelegate(actions = [], delegations = []) {
  const entries = [];
  const groups = new Map();
  let slot = -1;
  for (const action of actions || []) {
    const delegate = action?.delegate;
    if (delegate == null) {
      entries.push({ kind: "action", action });
      continue;
    }
    if (slot < 0) {
      slot = entries.length;
      entries.push(null);
    }
    let group = groups.get(delegate);
    if (!group) {
      group = { kind: "question", delegate, question: "", status: "", error: "", actions: [] };
      groups.set(delegate, group);
    }
    if (action.question) {
      group.question = action.question;
    }
    if (isDelegationAction(action)) {
      group.status = action.status || group.status;
      group.error = action.error || "";
    } else {
      group.actions.push(action);
    }
  }
  if (slot < 0) {
    return entries;
  }
  const questions = [...groups.values()]
    .sort((a, b) => a.delegate - b.delegate)
    .map((group) => {
      const delegation = Array.isArray(delegations) ? delegations[group.delegate - 1] : null;
      return {
        ...group,
        question: group.question || delegation?.question || "",
        status: delegation?.status || group.status || "running",
      };
    });
  entries.splice(slot, 1, ...questions);
  return entries;
}

function responseDelegations(response) {
  const delegations = response?.data?.delegations;
  return Array.isArray(delegations) ? delegations : null;
}

// actionLabel renders one streamed ActionEvent as a compact progress line,
// e.g. `query_catalog(id=table:db.products)`.
function actionLabel(action) {
  let arg = "";
  for (const key of ["id", "ids", "search", "name", "table", "kind", "for"]) {
    const value = action?.args?.[key];
    if (value != null) {
      arg = `${key}=${typeof value === "string" ? value : JSON.stringify(value)}`;
      break;
    }
  }
  const label = `${action.tool}${arg ? `(${arg})` : ""}`;
  return label.length > 96 ? `${label.slice(0, 96)}…` : label;
}

function AgentStatusAction({ status }) {
  return (
    <>
      <Sheet>
        <SheetTrigger asChild>
          <Button type="button" variant="ghost" size="sm" aria-label="Details" title="Details">
            <Info aria-hidden="true" />
            <span className="hidden sm:inline">Details</span>
          </Button>
        </SheetTrigger>
        <SheetContent side="right" className="grid w-[min(92vw,28rem)] grid-rows-[auto_1fr] sm:w-[28rem]">
          <SheetHeader className="pr-8">
            <SheetTitle>Agent</SheetTitle>
            <SheetDescription>{status.message}</SheetDescription>
          </SheetHeader>
          <AgentStatusDetails status={status} />
        </SheetContent>
      </Sheet>
    </>
  );
}

function AgentStatusDetails({ status }) {
  return (
    <div className="grid content-start gap-5 overflow-y-auto py-5">
      <dl className="grid gap-2.5 text-sm">
        <StatusRow label="Enabled" value={status.enabled ? "yes" : "no"} />
        <StatusRow label="API key" value={status.api_key_configured ? `set · ${status.api_key_env || "OPENAI_API_KEY"}` : `missing · ${status.api_key_env || "OPENAI_API_KEY"}`} />
        <StatusRow label="Model" value={[status.provider, status.model].filter(Boolean).join(" / ") || "openai"} />
        <StatusRow label="Endpoint" value={status.endpoint || "/api/v1/agent"} />
        <StatusRow label="MCP tool" value={status.mcp_tool || "ask_graphjin_agent"} />
        <StatusRow label="Timeout" value={`${status.timeout_seconds || 50}s`} />
        <StatusRow label="Max steps" value={status.max_steps} />
        <StatusRow label="Read-only" value={status.read_only ? "on" : "off"} />
        <StatusRow label="Trace" value={status.return_trace ? "on" : "off"} />
      </dl>
    </div>
  );
}

function StatusRow({ label, value }) {
  return (
    <div className="grid grid-cols-[7rem_minmax(0,1fr)] items-baseline gap-3">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 truncate font-mono text-xs">{value}</dd>
    </div>
  );
}

// AgentDisabledAlert says why the agent is off and what to do about it. On a
// server set up from the setup page the fix is the model step, so it offers
// that, and never tells a newcomer to go and set an environment variable.
export function AgentDisabledAlert({ status }) {
  const { bootstrap } = useConsole();
  const missingKey = status?.enabled && !status?.api_key_configured;
  if (missingKey && setupState(bootstrap).needsModel) {
    const isAdmin = bootstrap?.identity?.role === "admin";
    return (
      <Alert variant="warning">
        <AlertTitle>The agent has no model yet</AlertTitle>
        <AlertDescription>
          {isAdmin ? (
            <div className="grid justify-items-start gap-3">
              <span>It needs a model from a provider you have an account with.</span>
              <Button type="button" variant="secondary" onClick={() => returnToModelStep()}>Choose a model</Button>
            </div>
          ) : (
            <>Ask your admin to choose one.</>
          )}
        </AlertDescription>
      </Alert>
    );
  }
  return (
    <Alert variant="warning">
      <AlertTitle>{missingKey ? "Agent key is missing" : "Agent is not enabled"}</AlertTitle>
      <AlertDescription>
        {missingKey ? (
          <>Set <code>{status?.api_key_env || "OPENAI_API_KEY"}</code> in the environment DeepORG runs in.</>
        ) : (
          <>Enable <code>agent.enabled: true</code> and configure <code>agent.api_key_env</code> for DeepORG.</>
        )}
      </AlertDescription>
    </Alert>
  );
}

function ChatMessage({ message, onPinTask, onInspect, onApprovalDecided, rating, onRate }) {
  const isUser = message.role === "user";
  const response = message.response;
  return (
    <Message role={message.role}>
      <MessageContent className={cn(isUser && "items-end")}>
        {response && (
          <div className={cn("flex flex-wrap items-center justify-between gap-2", isUser && "justify-end")}>
            <div className="flex flex-wrap items-center gap-2">
              <Marker status={response.status || message.status || "answered"} />
              <ResponseSummaryBadges response={response} onInspect={onInspect} />
            </div>
            {!isUser && <CopyButton text={message.content} label="Copy answer" copiedLabel="Copied answer" />}
          </div>
        )}
        <Bubble variant={isUser ? "secondary" : "ghost"} align={isUser ? "end" : "start"} className="max-w-full overflow-hidden">
          <BubbleContent>
            {isUser ? <div className="whitespace-pre-wrap break-words">{message.content}</div> : <MarkdownContent value={message.content} />}
          </BubbleContent>
        </Bubble>
        {!isUser && response?.display?.length > 0 && <AnswerDisplays hints={response.display} />}
        {response?.status === "needs_approval" && response.approval && (
          <ApprovalCard approval={response.approval} onDecided={onApprovalDecided} />
        )}
        {response && <NoticeList notices={response.notices} onPinTask={onPinTask} />}
        {/* With no answer the errors already are the message, so they are not repeated. */}
        {hasValue(response?.answer) && response?.errors?.length > 0 && <NoticeFrame title="Agent errors" message={response.errors.map((error) => error.message).filter(Boolean).join(" · ")} variant="destructive" />}
        {!isUser && message.serverID && onRate && !failedResponse(response) && <AnswerFeedback messageID={message.serverID} rating={rating} onRate={onRate} />}
      </MessageContent>
    </Message>
  );
}

export function ResponseSummaryBadges({ response, onInspect }) {
  const delegations = responseDelegations(response);
  // A lead's ask_graphjin actions are the questions themselves, so they are
  // counted as questions rather than actions.
  const actionCount = Array.isArray(response.actions) ? response.actions.filter((action) => !isDelegationAction(action)).length : 0;
  const noticeCount = Array.isArray(response.notices) ? response.notices.length : 0;
  const actionText = `${actionCount} ${actionCount === 1 ? "action" : "actions"}`;
  return (
    <>
      {hasValue(response.data) && <Button type="button" variant="ghost" size="sm" onClick={() => onInspect({ response, tab: "data", title: "Agent result" })}>Data</Button>}
      {hasValue(response.evidence) && <Button type="button" variant="ghost" size="sm" onClick={() => onInspect({ response, tab: "evidence", title: "Evidence" })}>Evidence</Button>}
      {delegations ? (
        <Button type="button" variant="ghost" size="sm" onClick={() => onInspect({ response, tab: delegations.length > 0 ? "questions" : "actions", title: "Questions" })}>
          {delegations.length} {delegations.length === 1 ? "question" : "questions"} · {actionText}
        </Button>
      ) : actionCount > 0 && <Button type="button" variant="ghost" size="sm" onClick={() => onInspect({ response, tab: "actions", title: "Actions" })}>{actionText}</Button>}
      {noticeCount > 0 && <Badge variant="warning">{noticeCount} {noticeCount === 1 ? "notice" : "notices"}</Badge>}
      {response.trace_id && (
        <button type="button" className="inline-flex max-w-48 items-center truncate rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground" title={response.trace_id} onClick={() => onInspect({ response, tab: hasValue(response.trace) ? "trace" : "usage", title: "Run details" })}>
          trace {response.trace_id}
        </button>
      )}
    </>
  );
}

function PinnedTask({ taskID, task, isLoading, onClear }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 px-1">
      <div className="min-w-0">
        <p className="hud-label text-warning">Pinned task</p>
        <p className="truncate text-sm text-foreground">
          {isLoading ? "Loading…" : task?.goal || taskID}
        </p>
      </div>
      <div className="flex items-center gap-1">
        <Button asChild type="button" variant="ghost" size="sm">
          <Link to={`/user/tasks?task_id=${encodeURIComponent(taskID)}`}>Open trail</Link>
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={onClear} aria-label="Unpin task">
          Unpin
        </Button>
      </div>
    </div>
  );
}

function NoticeList({ notices, onPinTask }) {
  if (!Array.isArray(notices) || notices.length === 0) {
    return null;
  }
  return (
    <div className="grid w-full gap-2" aria-label={`${notices.length} agent notices`}>
      {notices.map((notice, index) => (
        <AgentNotice key={`${notice?.kind || "notice"}-${index}`} notice={notice || {}} onPinTask={onPinTask} />
      ))}
    </div>
  );
}

function AgentNotice({ notice, onPinTask }) {
  const taskIDs = Array.isArray(notice.task_ids) ? notice.task_ids.filter(Boolean) : [];
  const kind = notice.kind || "notice";

  if (kind === "watch_created") {
    return (
      <NoticeFrame title="Watch created" message={notice.message}>
        <Button asChild variant="link" size="sm" className="h-auto p-0">
          <Link to="/user/watches">Open watches</Link>
        </Button>
      </NoticeFrame>
    );
  }
  if (kind === "watch_events_unseen") {
    return (
      <NoticeFrame title={`${notice.count || "New"} unseen watch ${notice.count === 1 ? "event" : "events"}`}>
        <Button asChild variant="link" size="sm" className="h-auto p-0">
          <Link to="/user/watches">Open watch inbox</Link>
        </Button>
      </NoticeFrame>
    );
  }
  if (kind === "task_open_unlinked") {
    return (
      <NoticeFrame title="Open tasks aren’t linked to this run" message={notice.message}>
        <div className="flex flex-wrap gap-2">
          {taskIDs.map((taskID) => (
            <Button key={taskID} type="button" variant="link" size="sm" className="h-auto p-0" onClick={() => onPinTask(taskID)}>
              Continue {shortID(taskID)}
            </Button>
          ))}
        </div>
      </NoticeFrame>
    );
  }
  if (kind === "task_context_loaded") {
    return (
      <NoticeFrame title="Task context loaded" message={notice.message} variant="success">
        {taskIDs[0] && (
          <Button asChild variant="link" size="sm" className="h-auto p-0">
            <Link to={`/user/tasks?task_id=${encodeURIComponent(taskIDs[0])}`}>View trail</Link>
          </Button>
        )}
      </NoticeFrame>
    );
  }
  if (kind === "task_verify_failed") {
    return (
      <NoticeFrame title="Task verification failed" message={notice.message} variant="destructive">
        <div className="flex flex-wrap gap-2">
          {taskIDs.map((taskID) => (
            <Button key={taskID} asChild variant="link" size="sm" className="h-auto p-0">
              <Link to={`/user/tasks?task_id=${encodeURIComponent(taskID)}`}>Inspect {shortID(taskID)}</Link>
            </Button>
          ))}
        </div>
      </NoticeFrame>
    );
  }
  if (kind === "annotations_unshared") {
    return (
      <NoticeFrame title={`${notice.count || "Annotation"} ${notice.count === 1 ? "draft" : "drafts"} awaiting review`} message={notice.message}>
        <Button asChild variant="link" size="sm" className="h-auto p-0">
          <Link to="/user/artifacts">Review</Link>
        </Button>
      </NoticeFrame>
    );
  }
  if (kind === "unverified_figures") {
    return (
      <NoticeFrame
        title={`${notice.count === 1 ? "A figure" : `${notice.count || "Some"} figures`} not verified`}
        message={notice.message}
      />
    );
  }
  return <NoticeFrame title={kind.replaceAll("_", " ")} message={notice.message} />;
}

// AnswerFeedback rates an answer. "Wrong" asks what the right answer is; the
// server keeps it with the real conversation so it can become an eval case.
export function AnswerFeedback({ messageID, rating, onRate }) {
  const [correcting, setCorrecting] = React.useState(false);
  const [correction, setCorrection] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");

  async function rate(value, text = "") {
    setSaving(true);
    setError("");
    try {
      await onRate(messageID, value, text);
      setCorrecting(false);
    } catch (failure) {
      setError(failure.message || "Feedback was not saved.");
    } finally {
      setSaving(false);
    }
  }

  if (correcting) {
    return (
      <form
        aria-label="Correct this answer"
        className="grid w-full gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          void rate("down", correction.trim());
        }}
      >
        <Textarea
          aria-label="What should it have said?"
          placeholder="What should it have said?"
          value={correction}
          onChange={(event) => setCorrection(event.target.value)}
          className="min-h-16 text-sm"
        />
        <div className="flex items-center gap-2">
          <Button type="submit" size="sm" disabled={saving}>Send</Button>
          <Button type="button" size="sm" variant="ghost" disabled={saving} onClick={() => setCorrecting(false)}>Cancel</Button>
          {error && <span className="text-xs text-destructive">{error}</span>}
        </div>
      </form>
    );
  }
  return (
    <div className="-ml-1.5 flex items-center gap-1 text-xs text-muted-foreground" aria-label="Rate this answer">
      {rating === "up" && <span className="px-1.5">Marked helpful.</span>}
      {rating === "down" && <span className="px-1.5">Marked wrong.</span>}
      <button type="button" disabled={saving} className={cn("flex items-center gap-1.5 rounded-md px-1.5 py-1 transition-colors hover:bg-accent hover:text-foreground", rating === "up" && "text-success")} onClick={() => void rate("up")}>
        <ThumbsUp aria-hidden="true" className="size-3.5" />
        Helpful
      </button>
      <button type="button" disabled={saving} className={cn("flex items-center gap-1.5 rounded-md px-1.5 py-1 transition-colors hover:bg-accent hover:text-foreground", rating === "down" && "text-destructive")} onClick={() => setCorrecting(true)}>
        <ThumbsDown aria-hidden="true" className="size-3.5" />
        Wrong
      </button>
      {error && <span className="text-destructive">{error}</span>}
    </div>
  );
}

// ApprovalCard is a write the agent held for the user. The exact query runs
// only on Approve, once; the card reads the approval's current state, so a
// reloaded thread never offers a decision that was already made.
export function ApprovalCard({ approval, onDecided }) {
  const [state, setState] = React.useState({ status: "pending", error: "", result: null, outcome: null });
  const [deciding, setDeciding] = React.useState("");

  React.useEffect(() => {
    let cancelled = false;
    fetchApproval(approval.id)
      .then((row) => {
        if (!cancelled && row?.status) {
          setState({ status: row.status, error: row.error || "", result: row.result || null, outcome: row.outcome || null });
        }
      })
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [approval.id]);

  async function decide(decision) {
    setDeciding(decision);
    try {
      const row = await decideApproval(approval.id, decision, approval.hash);
      setState({ status: row?.status || decision, error: row?.error || "", result: row?.result || null });
      await onDecided?.();
    } catch (error) {
      setState((current) => ({ ...current, error: error.message || "The decision failed." }));
    } finally {
      setDeciding("");
    }
  }

  const pending = state.status === "pending";
  const preview = approval.preview || {};
  const sample = Array.isArray(preview.sample) ? preview.sample.slice(0, 3) : [];
  const configChanges = preview.kind === "config" && Array.isArray(preview.change_summary)
    ? preview.change_summary.filter((change) => typeof change === "string")
    : [];
  return (
    <section aria-label="Change awaiting approval" className="grid w-full gap-3 rounded-lg bg-card p-3 text-sm">
      <div className="min-w-0">
        <p className="font-semibold first-letter:uppercase">{approval.summary || "Change awaiting approval"}</p>
        <p className="mt-1 text-xs leading-5 text-muted-foreground">
          {preview.kind === "config"
            ? "A configuration change, checked but not applied. Only an admin can approve it."
            : preview.available
              ? `A trial run found ${preview.rows ?? 0} ${preview.rows === 1 ? "row" : "rows"} this would change.`
              : `Not previewed: ${preview.reason || "this source cannot be tried safely"}.`}
        </p>
        {configChanges.length > 0 && (
          <ul className="mt-1 list-disc pl-4 text-xs leading-5 text-muted-foreground">
            {configChanges.map((change, index) => <li key={index}>{change}</li>)}
          </ul>
        )}
      </div>
      {approval.expect && (
        <p className="text-xs leading-5 text-muted-foreground">Expected: {approval.expect}{state.outcome ? ` — ${outcomeText(state.outcome)}` : ""}</p>
      )}
      {sample.length > 0 && (
        <div className="grid gap-1 font-mono text-[0.6875rem] text-muted-foreground">
          {sample.map((row, index) => (
            <p key={index} className="truncate" title={JSON.stringify(row)}>{JSON.stringify(row)}</p>
          ))}
        </div>
      )}
      <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words font-mono text-[0.6875rem] leading-5 text-muted-foreground">{approval.query}</pre>
      {pending ? (
        <div className="flex flex-wrap items-center gap-2">
          <Button type="button" size="sm" disabled={Boolean(deciding)} onClick={() => decide("approve")}>
            {deciding === "approve" ? "Applying…" : "Approve"}
          </Button>
          <Button type="button" size="sm" variant="ghost" disabled={Boolean(deciding)} onClick={() => decide("reject")}>
            Reject
          </Button>
          {approval.expires_at && <span className="text-xs text-muted-foreground">Expires {formatApprovalTime(approval.expires_at)}</span>}
        </div>
      ) : (
        <p className={cn("text-xs", state.status === "executed" ? "text-success" : state.status === "failed" ? "text-destructive" : "text-muted-foreground")}>
          {approvalOutcome(state)}
        </p>
      )}
      {pending && state.error && <p className="text-xs text-destructive">{state.error}</p>}
    </section>
  );
}

// outcomeText says how a change's outcome check came out.
export function outcomeText(outcome) {
  switch (outcome?.status) {
    case "hit":
      return `it did (measured ${outcome.value})`;
    case "miss":
      return `it missed (measured ${outcome.value})`;
    case "error":
      return "the check could not run";
    case "pending":
    case "checking":
      return "checked once its window passes";
    default:
      return "";
  }
}

function approvalOutcome({ status, error }) {
  switch (status) {
    case "executed":
      return "Approved and applied.";
    case "failed":
      return `Approved, but the change failed and nothing was applied${error ? `: ${error}` : "."}`;
    case "rejected":
      return "Rejected. Nothing was changed.";
    case "expired":
      return "Expired. Nothing was changed.";
    case "approved":
      return "Approved. Applying…";
    default:
      return status;
  }
}

function formatApprovalTime(value) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return date.toLocaleString(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}

function NoticeFrame({ title, message, children, variant = "default" }) {
  return (
    <div className="grid gap-2 rounded-lg bg-card p-3 text-sm">
      <div className="min-w-0">
        <p className={cn(
          "font-semibold first-letter:uppercase",
          variant === "destructive" ? "text-destructive" : variant === "success" ? "text-success" : "text-foreground"
        )}>{title}</p>
        {message && <p className="mt-1 text-xs leading-5 text-muted-foreground">{message}</p>}
      </div>
      {children && <div className="flex flex-wrap gap-x-4 gap-y-1">{children}</div>}
    </div>
  );
}

// failedResponse reports a reply that is only an error. There is no answer
// to rate, so it gets no Helpful/Wrong buttons.
function failedResponse(response) {
  return response?.status === "error" && !hasValue(response?.answer);
}

function shortID(value) {
  if (typeof value !== "string" || value.length <= 18) {
    return value;
  }
  return `${value.slice(0, 8)}…${value.slice(-6)}`;
}

function payloadSummary(value) {
  if (Array.isArray(value)) {
    return `${value.length} ${value.length === 1 ? "item" : "items"}`;
  }
  if (value && typeof value === "object") {
    const count = Object.keys(value).length;
    return `${count} ${count === 1 ? "key" : "keys"}`;
  }
  if (typeof value === "string") {
    return `${value.length} chars`;
  }
  return typeof value;
}

function hasValue(value) {
  if (value == null) {
    return false;
  }
  if (typeof value === "string") {
    return value.trim() !== "";
  }
  if (Array.isArray(value)) {
    return value.length > 0;
  }
  if (typeof value === "object") {
    return Object.keys(value).length > 0;
  }
  return true;
}

function fallbackAnswer(response) {
  if (response?.status === "needs_clarification") {
    return "I need a little more detail before I can answer safely.";
  }
  if (response?.errors?.length) {
    return response.errors.map((error) => error.message).filter(Boolean).join("\n") || "The agent returned errors.";
  }
  return "The agent returned a response without an answer.";
}

function displayAnswer(response) {
  return extractClarificationQuestion(response?.answer) || response?.answer || fallbackAnswer(response);
}

function extractClarificationQuestion(answer) {
  if (typeof answer !== "string" || !answer.trim().startsWith("{")) {
    return "";
  }
  try {
    return findQuestion(JSON.parse(answer));
  } catch {
    return "";
  }
}

function findQuestion(value) {
  if (Array.isArray(value)) {
    for (const item of value) {
      const question = findQuestion(item);
      if (question) {
        return question;
      }
    }
    return "";
  }
  if (value && typeof value === "object") {
    if (typeof value.question === "string" && value.question.trim()) {
      return value.question.trim();
    }
    if (value.args) {
      return findQuestion(value.args);
    }
  }
  return "";
}

// historyFromMessages maps the visible chat into agent request history turns
// (most recent 12), carrying each assistant turn's status and the catalog ids
// it inspected as warm-start hints for the next run.
function historyFromMessages(messages) {
  return messages
    .filter((message) => (message.role === "user" || message.role === "assistant") && typeof message.content === "string" && message.content.trim() !== "")
    .slice(-12)
    .map((message) => {
      const turn = { role: message.role, content: message.content };
      if (message.role === "assistant") {
        if (message.status) {
          turn.status = message.status;
        }
        const catalogIDs = catalogIDsFromResponse(message.response);
        if (catalogIDs.length > 0) {
          turn.catalog_ids = catalogIDs;
        }
      }
      return turn;
    });
}

function catalogIDsFromResponse(response) {
  const evidence = response?.evidence;
  const protocol = evidence?.protocol || evidence;
  const ids = protocol?.catalog_detail_ids;
  if (!Array.isArray(ids)) {
    return [];
  }
  return ids.filter((id) => typeof id === "string" && id !== "").slice(0, 16);
}

function messageID() {
  if (typeof crypto !== "undefined" && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  return `${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

export default AgentChat;
