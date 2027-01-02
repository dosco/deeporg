import { PlanReview } from "@/components/PlanReview";
import React from "react";
import { Select } from "@/components/ui/select";
import { ChatCapabilities, ConnectionCard, CapabilitySummary, connectorLabel, useChatConnection } from "./ChatCapabilities";
import { ShareThread, SharedThread } from "./SharedThread";
import { PermissionReview } from "@/components/PermissionReview";
import { ChatPermissionReview } from "@/components/ChatPermissionReview";
import { ChatReview, useReviews } from "./Reviews";
import { workspaceServes } from "../app/workspaces";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Link, useLocation, useNavigate, useSearchParams } from "@/app/router";
import { ArrowUp, Bot, ChevronDown, CornerDownLeft, Info, MessageSquareText, MessagesSquare, Plus, Repeat, Sparkles, Square, ThumbsDown, ThumbsUp, Users } from "@/components/icons";
import { BrandMark } from "@/components/brand-mark";
import { Spinner } from "@/components/ui/spinner";

import { DataErrorState, LoadingState, StatusPill } from "../components/ui";
import {
  agentStatus,
  askAgentStream,
  botAction,
  cancelRun,
  changePersonalMetric,
  createThread,
  fetchThread,
  fetchRunAudit,
  listFeedback,
  sendFeedback,
  followRun,
  listProfiles,
  listThreads,
  markThreadSeen,
  profileHomeThread,
  updateThread,
} from "../services/agent";
import { fetchMissionTask } from "../services/mission";
import BusinessDefinitions from "./BusinessDefinitions";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Bubble, BubbleContent } from "@/components/ui/bubble";
import { Button, RowButton } from "@/components/ui/button";
import { CopyButton } from "@/components/ui/copy-button";
import { MarkdownContent } from "@/components/ui/markdown-content";
import { GraphQLBlock } from "@/components/graphql/GraphQLBlock";
import { Marker } from "@/components/ui/marker";
import { Message, MessageAvatar, MessageContent, MessageHeader } from "@/components/ui/message";
import { MessageScroller, MessageScrollerItem } from "@/components/ui/message-scroller";
import { readThreadPosition, threadPositionKey } from "@/lib/thread-position";
import { InspectorSplit } from "@/components/ui/resizable";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { useConsole } from "@/components/Layout/console-context";
import { InRail, useRailSlot } from "@/components/Layout/rail-slot";
import { returnToModelStep, setupState } from "@/services/session";
import { ChatMetricSuggestions } from "./MetricSuggestions";
import { ChatTeamChoices } from "./TeamMetrics";
import { ThreadDocument } from "./ThreadDocument";
import { DocumentSheet } from "./DocumentSheet";
import { AnswerDisplays } from "./AnswerDisplay";
import { ChatBlueprintDraft } from "./BlueprintFiles";
import { ChatRecurringBlueprint } from "./BlueprintRecurringDraft";
import { ContextInspector } from "./ContextTools";
import { ApprovalCard } from "@/components/ApprovalCard";
import { ChatDataApproval } from "@/components/ChatDataApproval";
import { isOrdinaryApprovalID } from "@/lib/chat-artifacts";

const initialMessages = [];
const transcriptDate = new Intl.DateTimeFormat(undefined, { weekday: "short", month: "short", day: "numeric", year: "numeric" });
const transcriptTime = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" });
// Limit prose width while leaving room for tables, code and result cards.
const transcriptProse = "[&>:is(p,ol,ul,blockquote)]:max-w-[68ch]";
// Keep only two pages of rich messages mounted. Either edge can fetch more.
const threadWindowSize = 100;
const initialTimeline = { messages: initialMessages, hasNewer: false, atStart: false, restore: null };
const primarySpeaker = { name: "Primary agent" };
const unknownSpeaker = { name: "Agent" };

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

// Thread contents, pending replies and drafts live outside the query cache.
// Give each operator a fresh chat even when the URL has not changed.
const AgentChat = () => {
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const [params] = useSearchParams();
  if (params.has("shared")) {
    return <SharedThread key={JSON.stringify([identityKey, params.get("shared"), params.get("grant")])} thread={params.get("shared")} grant={params.get("grant")} />;
  }
  return <OperatorChat key={identityKey} identityKey={identityKey} />;
};

const OperatorChat = ({ identityKey }) => {
  const { bootstrap } = useConsole();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const linkedTaskID = searchParams.get("task_id") || "";
  const linkedThreadID = searchParams.get("thread") || "";
  const messageSeq = Number(searchParams.get("message_seq") ?? searchParams.get("blueprint_seq"));
  const messageFocus = linkedThreadID && Number.isSafeInteger(messageSeq) && messageSeq > 0 ? messageSeq : 0;
  const queryClient = useQueryClient();
  const statusQuery = useQuery({
    queryKey: ["agent-status", identityKey],
    queryFn: agentStatus,
  });
  const [documentRef, setDocumentRef] = React.useState(null);
  const status = statusQuery.data;
  const threadsEnabled = status?.threads_enabled === true;
  // An explicit bot (including ?bot= for a fresh primary chat) or task
  // starts a separate draft. Only the bare Agent route defaults to Home.
  const defaultHome = threadsEnabled && !linkedThreadID && !linkedTaskID && !searchParams.has("bot") && !searchParams.has("permissions");
  const homeQuery = useQuery({
    queryKey: ["agent-home", identityKey],
    queryFn: async () => {
      const home = await profileHomeThread("default");
      if (!home?.id) throw new Error("Couldn't open Home.");
      return home.id;
    },
    enabled: defaultHome,
    staleTime: Infinity,
  });
  const threadID = linkedThreadID || (defaultHome && homeQuery.data) || "";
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
  const changeMetric = React.useCallback(async (command) => {
    const result = await changePersonalMetric(command);
    await queryClient.invalidateQueries({ queryKey: ["personal-metrics"] });
    return result;
  }, [queryClient]);
  const threadsQuery = useQuery({
    queryKey: ["agent-threads", identityKey],
    queryFn: listThreads,
    enabled: threadsEnabled,
  });
  const profilesQuery = useQuery({
    queryKey: ["agent-profiles", identityKey],
    queryFn: () => listProfiles(bootstrap?.identity?.user_ref),
    enabled: threadsEnabled,
  });
  const profiles = React.useMemo(() => profilesQuery.data || [], [profilesQuery.data]);
  const profilesByID = React.useMemo(() => new Map(profiles.map(profile => [profile.id, profile])), [profiles]);
  const threads = React.useMemo(() => threadsQuery.data || [], [threadsQuery.data]);
  const [openedThread, setOpenedThread] = React.useState(null);
  const [loadFailed, setLoadFailed] = React.useState(false);
  const [loadAttempt, retryLoad] = React.useReducer((n) => n + 1, 0);
  const activeThread = openedThread?.id === threadID ? openedThread : threads.find((thread) => thread.id === threadID);
  const atHome = defaultHome || activeThread?.is_home === true || Boolean(threadID && threadID === homeQuery.data);
  const openingHome = atHome && (!threadID || openedThread?.id !== threadID);
  const draftProfile = searchParams.get("bot") ?? undefined;
  const [mention, setMention] = React.useState(null);
  const [showMentions, setShowMentions] = React.useState(false);
  const composer = React.useRef(null);
  const [startingThread, setStartingThread] = React.useState(false);
  const startingThreadRef = React.useRef(false);
  const [threadError, setThreadError] = React.useState("");
  const activeProfile = profileForThread(threadID ? activeThread : { profile: draftProfile }, profiles);
  const changeProfile = useMutation({
    mutationFn: ({ id, profile }) => updateThread(id, { profile }),
    onSuccess: (thread) => {
      if (thread?.id === selectedThread.current) setOpenedThread(thread);
      return queryClient.invalidateQueries({ queryKey: ["agent-threads", identityKey] });
    },
    onError: (error, { id }) => {
      if (id === selectedThread.current) setThreadError(error.message);
    },
  });
  const draftBot = useMutation({
    mutationFn: (id) => botAction(bootstrap?.account?.id || bootstrap?.scope?.account_id, id, "draft", {}),
    onSuccess: (draft, id) => {
      if (selectedThread.current === id) navigate("/user/bots", { state: { draft, identityKey } });
    },
    onError: (error, id) => {
      if (selectedThread.current === id) setThreadError(error.message);
    },
  });
  const [timeline, setTimeline] = React.useState(initialTimeline);
  const pageRequest = React.useRef(null);
  const [page, setPage] = React.useState(null);
  const { messages, hasNewer, atStart, restore } = timeline;
  const positionKey = threadPositionKey(identityKey, threadID);
  const setMessages = (update) => setTimeline((current) => ({ ...current, messages: update(current.messages) }));
  const [inboxThread, setInboxThread] = React.useState(null);
  const fromInbox = activeThread?.channel === "notification" || inboxThread?.id === threadID;
  const inboxUnavailable = inboxThread?.id === threadID && inboxThread.available === false;
  // A correction typed into chat can supersede a suggestion in an older
  // message. This also covers a run that finished while the tab was away.
  const metric = !hasNewer && messages.at(-1)?.response?.evidence?.personal_metric;
  const savedRevision = metric?.saved ? metric.revision : undefined;
  React.useEffect(() => {
    if (savedRevision) void queryClient.invalidateQueries({ queryKey: ["personal-metrics", identityKey] });
  }, [savedRevision, queryClient, identityKey]);
  // After an approval decision the server posts its outcome into the thread;
  // reload so it shows below the card.
  const selectedThread = React.useRef(threadID);
  const hideInboxThread = React.useCallback((id) => {
    setInboxThread({ id, available: false });
    setTimeline(initialTimeline);
    setInspection(null);
  }, []);
  const showThread = React.useCallback((thread, position) => {
    if (thread.source_available === false) {
      hideInboxThread(thread.id);
      return;
    }
    setOpenedThread(thread);
    const sourced = thread.channel === "notification";
    setInboxThread(sourced ? { id: thread.id, available: thread.source_available } : null);
    const fresh = messagesFromThread(thread);
    setTimeline((current) => {
      if (position || current.messages[0]?.threadID !== thread.id || !fresh.length) {
        return { ...initialTimeline, messages: fresh, hasNewer: thread.hasNewer, restore: position };
      }
      return mergeLatest(current, fresh);
    });
  }, [hideInboxThread]);
  const reloadThread = React.useCallback(async () => {
    if (!threadID) {
      return;
    }
    const thread = await fetchThread(threadID);
    if (thread && selectedThread.current === threadID) {
      showThread(thread);
    }
  }, [showThread, threadID]);
  React.useEffect(() => {
    if (!fromInbox) return undefined;
    const refresh = () => {
      void reloadThread().catch((error) => {
        if (selectedThread.current === threadID && [401, 403, 404].includes(error.status)) hideInboxThread(threadID);
      });
    };
    window.addEventListener("focus", refresh);
    return () => window.removeEventListener("focus", refresh);
  }, [fromInbox, hideInboxThread, reloadThread, threadID]);
  const [activeRunID, setActiveRunID] = React.useState("");
  const [resuming, setResuming] = React.useState(false);
  const accessStarter = React.useMemo(() => {
    if (threadID || draftProfile || linkedTaskID) return "";
    const mode = searchParams.get("permissions");
    const bot = searchParams.get("for");
    if (mode === "mine") return "What access do I have in this account?";
    if (mode === "account") return "Help me review access for someone in this account.";
    if (mode === "job") return "What access would this job need? ";
    if (mode === "bot" && /^(?:(?:artifact|agent_profile):)?[a-zA-Z0-9_-]{1,80}$/.test(bot || "")) {
      return bot === "default" ? "What can the primary bot access in my chats?"
        : `What can the bot with ID ${bot} access in my chats?`;
    }
    return "";
  }, [threadID, draftProfile, linkedTaskID, searchParams]);
  const [instruction, setInstruction] = React.useState(accessStarter);
  const previousStarter = React.useRef(accessStarter);
  React.useEffect(() => {
    const previous = previousStarter.current;
    previousStarter.current = accessStarter;
    // My access is available while a chat is already open. Preserve
    // anything the person has typed and never send a starter automatically.
    setInstruction((draft) => !draft || draft === previous ? accessStarter : draft);
  }, [accessStarter]);
  const [pendingActions, setPendingActions] = React.useState([]);
  // The reply as it streams in; replaced by the final answer when it lands.
  const [streamingText, setStreamingText] = React.useState("");
  const [pendingSpeaker, setPendingSpeaker] = React.useState(null);
  const [inspection, setInspection] = React.useState(null);
  const [pinnedTaskID, setPinnedTaskID] = React.useState(linkedTaskID);
  const ownedThread = threadsEnabled && activeThread?.owner_ref &&
    activeThread.owner_ref === bootstrap?.identity?.user_ref;
  const privateMetricThread = !pinnedTaskID && ownedThread && !activeThread.profile && activeThread.channel === "web";
  const incomingDocument = useLocation()?.state?.documentAttachment;
  const [attachment, setAttachment] = React.useState(() =>
    incomingDocument?.identity === identityKey && !threadID ? incomingDocument : null);
  React.useEffect(() => {
    if (incomingDocument) navigate("/user/agent?bot=", {replace:true, state:null});
  }, [incomingDocument, navigate]);
  const canAttach = threadsEnabled && !pinnedTaskID && !fromInbox && !activeProfile && (privateMetricThread || !threadID);
  const attached = canAttach && attachment?.thread===threadID && attachment.identity===identityKey ? attachment : null;
  React.useEffect(() => {
    setDocumentRef(null);
    setAttachment(prev=>prev?.thread===threadID && prev.identity===identityKey ? prev : null);
  }, [identityKey, threadID]);
  const canRememberMetric = status?.personal_metrics_writable && privateMetricThread;
  const canReview = ownedThread && ["web", "watch"].includes(activeThread.channel) && workspaceServes(bootstrap, "user", "gj_review");
  const reviewQuery = useReviews(identityKey, threadID, Boolean(canReview && threadID && messages.some((msg) => msg.response?.review?.id)));
  const pinnedTaskQuery = useQuery({
    queryKey: ["mission", "task", identityKey, pinnedTaskID],
    queryFn: () => fetchMissionTask(pinnedTaskID),
    enabled: Boolean(pinnedTaskID),
  });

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
  // Browser navigation can switch chats even while the thread picker is disabled.
  React.useLayoutEffect(() => {
    if (selectedThread.current === threadID) return;
    selectedThread.current = threadID;
    pageRequest.current = null;
    setPage(null);
    setOpenedThread(null);
    setInspection(null);
    setLoadFailed(false);
    setTimeline(initialTimeline);
    setPendingActions([]);
    setStreamingText("");
    setPendingSpeaker(null);
    setActiveRunID("");
    setResuming(false);
  }, [threadID]);
  React.useEffect(() => {
    if (!threadsEnabled || !threadID) {
      return undefined;
    }
    if (skipNextThreadLoad.current) {
      skipNextThreadLoad.current = false;
      return undefined;
    }
    let cancelled = false;
    setLoadFailed(false);
    async function load() {
      const saved = messageFocus ? { seq: messageFocus, offset: 0 } : readThreadPosition(positionKey);
      let thread;
      if (saved) {
        const [older, newer] = await Promise.all([
          fetchThread(threadID, saved.seq).catch(() => null),
          fetchThread(threadID, undefined, saved.seq - 1),
        ]);
        if (cancelled) return;
        if (newer?.source_available === false || older?.source_available === false) {
          hideInboxThread(threadID);
          return;
        }
        if (newer?.messages.some((row) => row.seq === saved.seq)) {
          thread = { ...newer, messages: [...(older?.messages ?? []), ...newer.messages] };
        }
      }
      thread ??= await fetchThread(threadID);
      if (cancelled) return;
      if (!thread) throw new Error("Conversation unavailable");
      const position = saved && thread.messages.some((row) => row.seq === saved.seq) ? saved : { latest: true };
      showThread(thread, position);
      if (thread.unread && !position.seq) {
        void markSeen(threadID);
      }
      if (thread.active_run_id && thread.source_available !== false) {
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
          const focus = messageFocus && position.seq ? position : undefined;
          if (!focus || finished.messages.some(row => row.seq === focus.seq)) showThread(finished, focus);
        }
        if (!position.seq) await markSeen(threadID);
      }
    }
    void load().catch(() => { if (!cancelled) setLoadFailed(true); });
    return () => {
      cancelled = true;
    };
  }, [threadID, threadsEnabled, queryClient, markSeen, showThread, hideInboxThread, loadAttempt, positionKey, messageFocus]);

  const mutation = useMutation({
    mutationFn: (vars) =>
      askAgentStream(vars, {
        onAction: (action) => (vars.thread_id || "") === selectedThread.current && setPendingActions((current) => [...current, action]),
        onRun: (run) => (vars.thread_id || "") === selectedThread.current && setActiveRunID(run?.run_id || ""),
        onDelta: (delta) => (vars.thread_id || "") === selectedThread.current && setStreamingText((current) => (delta?.reset ? "" : current) + (delta?.text || "")),
      }),
  });

  const ready = status?.ready === true;
  const pending = mutation.isPending || resuming || startingThread;
  const canChooseBot = threadsEnabled && !atHome && !pinnedTaskID && !fromInbox && (!threadID || (
    ownedThread && activeThread.channel === "web" && !threadID.startsWith("th_home_")
  ));
  const botChoice = threadID ? activeThread?.profile || "" : draftProfile ?? "";

  // A different tab can win the continuation, or its HTTP response can
  // be lost. Refresh from the saved thread when a result is missing here.
  const missingReviewRuns = (canReview && !hasNewer ? reviewQuery.data ?? [] : [])
    .filter((row) => row.thread_id === threadID && ["completed", "failed"].includes(row.status))
    .map((row) => row.detail.result_run_id)
    .filter((id) => id && !messages.some((msg) => msg.role === "assistant" && msg.runID === id))
    .join(",");
  React.useEffect(() => {
    if (!missingReviewRuns || pending) return;
    let cancelled = false;
    void fetchThread(threadID).then((thread) => {
      if (cancelled || !thread) return;
      showThread(thread);
      if (thread.unread) void markSeen(threadID);
    }).catch(() => {});
    return () => { cancelled = true; };
  }, [missingReviewRuns, pending, threadID, markSeen, showThread]);

  const first = messages[0];
  const last = messages.at(-1);
  const hasEarlier = !atStart && first?.threadID === threadID && first.seq > 1;
  const pageState = page?.thread === threadID ? page : null;

  async function loadPage(direction, manual = false) {
    if (!threadID || inboxUnavailable || (pending && direction !== "latest")) return;
    if ((direction === "earlier" && !hasEarlier) || (direction === "newer" && !hasNewer)) return;
    const inflight = pageRequest.current;
    if (inflight?.thread === threadID && (direction !== "latest" || inflight.direction === "latest")) return;
    if (pageState?.error && pageState.direction === direction && !manual) return;
    const request = { thread: threadID, direction };
    pageRequest.current = request;
    setPage(request);
    try {
      const before = direction === "earlier" ? first.seq : undefined;
      const after = direction === "newer" ? last.seq : undefined;
      const thread = await fetchThread(threadID, before, after);
      if (pageRequest.current !== request || selectedThread.current !== threadID) return;
      if (!thread) throw new Error("Conversation unavailable");
      if (thread.source_available === false) {
        setPage(null);
        hideInboxThread(threadID);
        return;
      }
      if (direction === "latest") {
        showThread(thread, { latest: true });
        if (thread.unread) void markSeen(threadID);
      } else {
        const next = messagesFromThread(thread);
        setTimeline((current) => {
          if (direction === "earlier" && current.messages[0]?.seq === before) {
            const combined = [...next, ...current.messages];
            return { ...current, atStart: next.length === 0, hasNewer: current.hasNewer || combined.length > threadWindowSize,
              messages: combined.slice(0, threadWindowSize) };
          }
          if (direction === "newer" && current.messages.at(-1)?.seq === after) {
            const combined = [...current.messages, ...next];
            return { ...current, hasNewer: thread.hasNewer, atStart: current.atStart && combined.length <= threadWindowSize,
              messages: combined.slice(-threadWindowSize) };
          }
          return current;
        });
      }
      setPage(null);
    } catch {
      if (pageRequest.current === request && selectedThread.current === threadID) setPage({ ...request, error: true });
    } finally {
      if (pageRequest.current === request) pageRequest.current = null;
    }
  }

  function jumpToLatest() {
    if (hasNewer) {
      void loadPage("latest", true);
      return;
    }
    // A pending prepend could evict the latest page after the jump.
    pageRequest.current = null;
    setPage(null);
  }

  const canMention = !attached && threadsEnabled && !pinnedTaskID && !fromInbox && (!threadID || (ownedThread && activeThread.channel === "web"));
  const connection = useChatConnection(identityKey, threadID, canMention && ready, !!instruction);
  const mentionBots = activeProfile ? [{ ...primarySpeaker, id: "default" }, ...profiles] : profiles;
  function addressedBot(text) {
    if (!canMention || !text.startsWith("@")) return null;
    if (mention && text.startsWith("@" + mention.name + " ")) return mention;
    return matchBotMention(text, mentionBots);
  }
  const composerBot = addressedBot(instruction.trimStart()) || activeProfile;
  const request = !hasNewer && messages.at(-1)?.response?.connection_request;
  const requestedBot = profiles.find(bot => bot.id === request?.bot);
  const previous = messages.at(-2);
  function continueQuestion() {
    const prefix = requestedBot ? "@" + requestedBot.name + " " : "";
    setMention(requestedBot || null);
    setInstruction(prefix && !previous.content.startsWith(prefix) ? prefix + previous.content : previous.content);
    composer.current?.focus();
  }
  const suggestions = canMention && !mention && (showMentions || instruction.startsWith("@"))
    ? mentionBots.filter((bot) => showMentions || bot.name.toLowerCase().startsWith(instruction.slice(1).toLowerCase())).slice(0, 6) : [];

  function chooseMention(bot) {
    setMention(bot);
    setInstruction("@" + bot.name + " " + (showMentions ? instruction : ""));
    setShowMentions(false);
    composer.current?.focus();
  }

  const inputDisabled = !ready || pending || openingHome || inboxUnavailable || changeProfile.isPending;
  const canSubmit = !inputDisabled && instruction.trim().length > 0;

  function selectThread(nextID, { home = false } = {}) {
    setThreadError("");
    setMention(null);
    setShowMentions(false);
    const next = new URLSearchParams(searchParams);
    next.delete("bot");
    next.delete("permissions");
    next.delete("for");
    if (nextID !== threadID) {
      next.delete("message_seq");
      next.delete("blueprint_seq");
    }
    if (home) next.delete("task_id");
    if (nextID) {
      next.set("thread", nextID);
    } else {
      next.delete("thread");
      if (!home) next.set("bot", "");
    }
    setSearchParams(next, { replace: false });
    if (home ? !atHome : nextID !== threadID) {
      setTimeline(initialTimeline);
      setInspection(null);
    }
  }

  // Each bot has a home thread, created on first use.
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

  function attachSelection(selection, title) {
    setDocumentRef(null);
    setMention(null);
    setShowMentions(false);
    setAttachment({selection, title, thread:threadID, identity:identityKey});
    requestAnimationFrame(() => composer.current?.focus());
  }

  async function submitInstruction(override, choiceRevision) {
    const text = (typeof override === "string" ? override : instruction).trim();
    if (!text || inputDisabled || startingThreadRef.current) {
      return;
    }

    const selection = typeof override !== "string" ? attached?.selection : undefined;
    let addressed;
    let question = text;
    if (canMention && text.startsWith("@") && !choiceRevision) {
      addressed = addressedBot(text);
      if (!addressed) {
        setThreadError("Choose one available bot and enter a question after its name.");
        return;
      }
      question = text.slice(addressed.name.length + 1).trim();
    }
    const turnSpeaker = addressed || activeProfile || primarySpeaker;
    setThreadError("");
    if (!choiceRevision) setInstruction("");
    // Prior turns become the request history so follow-ups and clarification
    // answers keep their conversation context (the agent still re-discovers
    // its own evidence every run). A thread carries its own stored history.
    const history = threadsEnabled ? [] : historyFromMessages(messages);
    let currentThreadID = threadID;
    if (threadsEnabled && !currentThreadID) {
      startingThreadRef.current = true;
      setStartingThread(true);
      try {
        const thread = await createThread({ profile: pinnedTaskID || selection ? "" : draftProfile || "" });
        if (!thread?.id) throw new Error("Couldn't start the chat.");
        if (selectedThread.current !== threadID) return;
        currentThreadID = thread.id;
        selectedThread.current = currentThreadID;
        // The new thread's messages are already on screen.
        skipNextThreadLoad.current = true;
        setOpenedThread(thread);
        selectThread(currentThreadID);
      } catch (error) {
        setInstruction(text);
        setThreadError(error.message || "Couldn't start the chat.");
        return;
      } finally {
        startingThreadRef.current = false;
        setStartingThread(false);
      }
    }
    setMention(null);
    setShowMentions(false);
    if (selection?.edit) setAttachment(null);
    else if (selection && currentThreadID!==threadID) setAttachment({...attached,thread:currentThreadID});
    const userMessage = {
      id: messageID(),
      role: "user",
      threadID: currentThreadID,
      content: text,
    };
    // Sending from an older page returns to the live end. Cancel a
    // pending page request before showing the optimistic message.
    pageRequest.current = null;
    setPage(null);
    setTimeline((current) => {
      const appended = [...(current.hasNewer ? [] : current.messages), userMessage];
      return {
        ...current,
        messages: currentThreadID ? appended.slice(-threadWindowSize) : appended,
        atStart: current.atStart && !current.hasNewer && appended.length <= threadWindowSize,
        hasNewer: false,
        restore: { latest: true },
      };
    });
    setPendingActions([]);
    setStreamingText("");
    setPendingSpeaker(turnSpeaker);

    try {
      const response = await mutation.mutateAsync({
        instruction: question,
        document_selection: selection,
        bot_id: addressed?.id,
        history: history.length ? history : undefined,
        task_id: fromInbox ? undefined : pinnedTaskID || undefined,
        thread_id: currentThreadID || undefined,
        metric_choice_revision: choiceRevision,
      });
      if (response.connector_context) void queryClient.invalidateQueries({ queryKey: ["lead-extensions", identityKey] });
      if (selectedThread.current !== currentThreadID) return;
      setMessages((current) => [
        ...current,
        {
          id: messageID(),
          threadID: currentThreadID,
          role: "assistant",
          speaker: turnSpeaker,
          content: displayAnswer(response),
          response,
          status: response.status || "answered",
        },
      ]);
    } catch (error) {
      if (selection && selectedThread.current===currentThreadID) {
        setAttachment(null);
        setThreadError("Could not use this selection. Reopen the document to check the revision and your access.");
        setInstruction(text);
      }
      if (selectedThread.current === currentThreadID) {
        if (fromInbox && [401, 403, 404].includes(error.status)) hideInboxThread(currentThreadID);
        else setMessages((current) => [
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
      }
    } finally {
      if (selectedThread.current === currentThreadID) {
        setPendingActions([]);
        setStreamingText("");
        setPendingSpeaker(null);
        setActiveRunID("");
      }
      if (threadsEnabled && currentThreadID && selectedThread.current === currentThreadID) {
        // Reload the stored messages so the answer carries its server id,
        // which rating it needs.
        const stored = await fetchThread(currentThreadID).catch(() => null);
        if (stored && selectedThread.current === currentThreadID && (stored.messages.length || stored.channel === "notification")) {
          showThread(stored);
        }
      }
      if (threadsEnabled && selectedThread.current === currentThreadID) {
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
    if (!showMentions && suggestions.length === 1 && !event.shiftKey) {
      event.preventDefault();
      chooseMention(suggestions[0]);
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
    if (threadID) next.set("thread", threadID);
    next.set("task_id", taskID);
    setSearchParams(next, { replace: true });
  }

  function clearPinnedTask() {
    setPinnedTaskID("");
    const next = new URLSearchParams(searchParams);
    next.delete("task_id");
    if (!threadID && !next.has("bot")) next.set("bot", "");
    setSearchParams(next, { replace: true });
  }

  const railSlot = useRailSlot();
  const [chatsOpen, setChatsOpen] = React.useState(false);
  const threadList = (
    <ThreadList
      threads={threads}
      profiles={profiles}
      activeID={threadID}
      ownerRef={bootstrap?.identity?.user_ref}
      atHome={atHome}
      onHome={() => { selectThread("", { home: true }); setChatsOpen(false); }}
      onSelect={(id) => { selectThread(id); setChatsOpen(false); }}
      onSelectProfile={(profile) => { void selectProfile(profile); setChatsOpen(false); }}
      onNewBot={() => { setChatsOpen(false); navigate("/user/bots?new=1"); }}
      disabled={pending}
    />
  );

  const providerLabel = [status?.provider, status?.model].filter(Boolean).join(" / ") || "provider pending";
  const desktop = useDesktopLayout();

  const emptyChat = !messages.length && !pending && !inboxUnavailable;
  const chatSurface = (
    <div className="relative grid h-full min-h-0 min-w-0 grid-cols-[minmax(0,1fr)] grid-rows-[minmax(0,1fr)_auto] overflow-hidden">
      <MessageScroller key={threadID} pending={pending} empty={emptyChat} followOnPending={false}
        positionKey={positionKey} restore={restore} hasNewer={hasNewer}
        onEarlier={hasEarlier ? () => void loadPage("earlier") : undefined}
        onNewer={hasNewer ? () => void loadPage("newer") : undefined}
        onJumpToLatest={jumpToLatest}
        onReachedLatest={() => { if (activeThread?.unread) void markSeen(threadID); }}>
        {hasEarlier && (
          <MessageScrollerItem>
            <Button variant="outline" size="sm" disabled={pending || Boolean(pageState && !pageState.error)}
              onClick={() => void loadPage("earlier", true)}>
              {pageState?.direction === "earlier" && pageState.error ? "Retry earlier messages"
                : pageState?.direction === "earlier" ? "Loading earlier messages…" : "Show earlier messages"}
            </Button>
          </MessageScrollerItem>
        )}
        {openingHome && !inboxUnavailable ? (
          (homeQuery.isError && !threadID) || loadFailed ? (
            <div className="my-auto grid justify-items-center gap-2">
              <p role="alert">Couldn't open Home.</p>
              <Button variant="outline" onClick={() => threadID ? retryLoad() : homeQuery.refetch()}>Try again</Button>
            </div>
          ) : <LoadingState label="Opening Home" />
        ) : inboxUnavailable ? (
          <MessageScrollerItem>
            <p role="alert" className="text-sm">The source for this conversation is no longer available to you.</p>
          </MessageScrollerItem>
        ) : emptyChat ? (
          <div className="my-auto min-w-0">
            {fromInbox && ready
              ? <p className="text-sm text-muted-foreground">Ask a question about the item you opened from Inbox.</p>
              : <EmptyAgentState status={status} bot={activeProfile} onSelectPrompt={(text) => void submitInstruction(text)} />}
          </div>
        ) : (
          messages.map((message, index) => (
            <React.Fragment key={message.id}>
              {message.day && message.day !== messages[index - 1]?.day && (
                <div className="flex items-center gap-3 text-xs font-medium text-muted-foreground">
                  <span aria-hidden="true" className="h-px flex-1 bg-border" />
                  <time data-slot="transcript-date" dateTime={message.createdAt}>{message.day}</time>
                  <span aria-hidden="true" className="h-px flex-1 bg-border" />
                </div>
              )}
              <MessageScrollerItem id={message.id} seq={message.seq}>
                <ChatMessage message={message} speaker={messageSpeaker(message, profilesByID)}
                  mention={message.role === "user" ? matchBotMention(message.content, mentionBots) : null}
                  connectionCard={index === messages.length - 1 && request && canMention && ready && !pending &&
                    (!request.bot ? !botChoice : requestedBot) && threadID && message.threadID === threadID &&
                    <ConnectionCard request={request} name={requestedBot?.name} onOpen={connection.open}
                      onContinue={!instruction && previous?.role === "user" && previous.threadID === threadID && previous.content ? continueQuestion : undefined} />} reviewQuery={canReview ? reviewQuery : null} reviewRoutes={status?.review_routes || []} rankings={status?.review_rankings || []} pending={pending} onPinTask={pinTask} onInspect={setInspection} onApprovalDecided={reloadThread} olderPage={hasNewer}
                  onDocument={status?.documents_enabled ? setDocumentRef : undefined}
                  onSelection={canAttach && ready && !pending && status?.documents_enabled ? attachSelection : undefined}
                  onSaveDocument={!hasNewer && status?.documents_writable && ready && privateMetricThread && !pending && index === messages.length - 1
                    ? () => void submitInstruction("Create a private document from your last answer. Check the data again and include a chart and table if appropriate.") : undefined}
                  onMetric={canRememberMetric ? changeMetric : undefined}
                  onChooseTeam={!hasNewer && index === messages.length - 1 && !pending && ready && privateMetricThread
                    ? (team, revision) => void submitInstruction("Use " + team, revision) : undefined}
                  rating={message.serverID ? ratings[message.serverID] : undefined} onRate={threadsEnabled && !fromInbox ? rateAnswer : undefined} />
              </MessageScrollerItem>
            </React.Fragment>
          ))
        )}
        {hasNewer && (
          <MessageScrollerItem>
            <Button variant="outline" size="sm" disabled={pending || Boolean(pageState && !pageState.error)}
              onClick={() => void loadPage("newer", true)}>
              {pageState?.direction === "newer" && pageState.error ? "Retry newer messages"
                : pageState?.direction === "newer" ? "Loading newer messages…" : "Show newer messages"}
            </Button>
            {pageState?.direction === "latest" && pageState.error && <p role="alert">Couldn't open the latest messages. Try again.</p>}
          </MessageScrollerItem>
        )}
        {pending && !hasNewer && (
          <MessageScrollerItem>
            <ThinkingMessage actions={pendingActions} text={streamingText} speaker={pendingSpeaker || unknownSpeaker} />
          </MessageScrollerItem>
        )}
      </MessageScroller>

      <form className="mx-auto w-full min-w-0 grid max-w-3xl grid-cols-1 gap-3 px-(--gutter) pb-(--gutter) pt-2 empty:hidden" onSubmit={handleSubmit}>
        {!ready && !emptyChat && !inboxUnavailable && <AgentUnavailableAlert status={status} />}
        {threadError && <p role="alert" className="text-sm text-destructive">{threadError}</p>}
        {pinnedTaskID && !fromInbox && (
          <PinnedTask taskID={pinnedTaskID} task={pinnedTaskQuery.data} isLoading={pinnedTaskQuery.isLoading} onClear={clearPinnedTask} />
        )}
        {(ready || pending) && !inboxUnavailable && (
          <div className="compose-box min-w-0">
            {attached && <div className="flex items-center gap-2 border-b border-border px-3 py-1.5 text-xs" aria-label="Document selection">
              <span className="font-medium text-brand">{attached.selection.edit ? "Edit once" : "Ask privately"}</span>
              <ThreadDocument compact target={attached.selection} title={attached.title} onOpen={setDocumentRef}/>
              <Button type="button" size="sm" variant="ghost" onClick={()=>setAttachment(null)}>Remove</Button>
            </div>}
            {attached?.selection.edit && <p className="px-3 pt-2 text-xs text-muted-foreground">
              Your chat stays private. Anyone with access to the document can see saved changes.
            </p>}
            {suggestions.length > 0 && (
              <div className="grid gap-1 border-b border-border px-4 py-2" aria-label="Mention a bot">
                {suggestions.map((bot) => (
                  <RowButton key={bot.id} className="flex rounded-lg px-2 py-1.5 text-sm"
                    onClick={() => chooseMention(bot)}>
                    <span>{bot.icon} @{bot.name}</span>
                    <span className="truncate text-xs text-muted-foreground">{bot.description || (bot.mine ? "Mine" : "Shared")}</span>
                  </RowButton>
                ))}
              </div>
            )}
            <Textarea compose
              ref={composer}
              value={instruction}
              onChange={(event) => {
                const value = event.target.value;
                if (mention && !value.startsWith("@" + mention.name + " ")) setMention(null);
                setShowMentions(false);
                setInstruction(value);
              }}
              onKeyDown={handleInstructionKeyDown}
              aria-label="Ask a question"
              placeholder="Ask a question"
              disabled={inputDisabled}
              rows={2}
              className="min-h-16 resize-none px-4 py-3"
            />
            <div className="flex flex-wrap items-center justify-end gap-3 px-3 pb-3">
              {canMention && (
                <div className="mr-auto flex items-center gap-1">
                  <ChatCapabilities key={threadID + "/" + (composerBot?.id || botChoice)}
                    bot={composerBot?.id || botChoice} name={composerBot?.name} onOpen={connection.open} />
                  {profiles.length > 0 && <Button type="button" variant="ghost" size="sm" disabled={inputDisabled}
                    aria-label="Mention a bot for this message" title="Ask a bot for this message only"
                    onClick={() => {
                      if (mention) setInstruction(instruction.slice(mention.name.length + 2));
                      setMention(null);
                      setShowMentions(!showMentions);
                      composer.current?.focus();
                    }}>@</Button>}
                  {threadID && messages.length > 0 && (
                    <Button type="button" size="sm" variant="ghost" disabled={pending || draftBot.isPending}
                      onClick={() => draftBot.mutate(threadID)}>{draftBot.isPending ? "Drafting…" : "Save as bot"}</Button>
                  )}
                </div>
              )}
              {!pending && <span aria-hidden="true" className="hidden items-center gap-1 font-mono text-[0.6875rem] text-muted-foreground sm:flex"><CornerDownLeft className="size-3" />send<span>· ⇧↵ new line</span></span>}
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
        )}
      </form>
      {connection.panel}
    </div>
  );

  return (
    <div className="h-[calc(100dvh-var(--chrome-top)-var(--chrome-bottom))] min-h-[20rem] overflow-hidden">
      {statusQuery.isPending && !statusQuery.error ? (
        <div className="p-6"><LoadingState /></div>
      ) : statusQuery.error || !status ? (
        <div className="p-6"><DataErrorState error={statusQuery.error || { kind: "unavailable" }} permissionMessage="Sign in to use the agent." unavailableMessage="Couldn't reach the agent." /></div>
      ) : (
        <div className="grid h-full min-h-0 min-w-0 grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)]">
          <div className="flex min-h-16 min-w-0 items-center justify-between gap-2 px-(--gutter) py-2">
            <div className="flex min-w-0 items-center gap-3">
              <span aria-hidden="true" className="tone-tile">{activeProfile?.icon || (activeProfile ? <Users className="size-[1.125rem]" /> : <Bot className="size-[1.125rem]" />)}</span>
              <div className="min-w-0">
                <div className="flex min-w-0 items-center gap-2">
                  <h1 className="truncate text-[0.9375rem] font-bold tracking-tight">{atHome ? "Home" : activeProfile?.name || "Agent"}</h1>
                  {(ready || !emptyChat) && <span className="max-sm:sr-only"><StatusPill status={ready ? "ready" : "off"} /></span>}
                </div>
                {atHome && <p className="text-xs text-muted-foreground">Private chat</p>}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              {status?.documents_enabled && <Button type="button" variant="ghost" size="sm" onClick={() => setDocumentRef({})}>Documents</Button>}
              {canChooseBot && (
                <Select aria-label="Conversation bot" compact className="max-w-28 sm:max-w-44 [&>select]:text-xs"
                  value={botChoice} disabled={pending || changeProfile.isPending || Boolean(activeThread?.active_run_id) || profilesQuery.isPending}
                  onChange={(event) => {
                    const profile = event.target.value;
                    setThreadError("");
                    if (threadID) changeProfile.mutate({ id: threadID, profile });
                    else {
                      const next = new URLSearchParams(searchParams);
                      next.set("bot", profile);
                      setSearchParams(next, { replace: true });
                    }
                  }}>
                  <option value="">Primary bot</option>
                  {botChoice && !activeProfile && <option value={botChoice}>Bot unavailable</option>}
                  {profiles.map((profile) => <option key={profile.id} value={profile.id}>{profile.name}</option>)}
                </Select>
              )}
              {threadsEnabled && !railSlot && (
                <Sheet open={chatsOpen} onOpenChange={setChatsOpen}>
                  <SheetTrigger as={Button} type="button" variant="ghost" size="sm" aria-label="Chats" title="Chats">
                    <MessagesSquare aria-hidden="true" />
                    <span className="hidden lg:inline">Chats</span>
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
              {status?.thread_sharing_enabled && !atHome && threadID && activeThread?.channel === "web" && !activeThread.profile && (
                <ShareThread key={threadID} thread={threadID} messages={messages} pending={pending} />
              )}
              {threadsEnabled && (ready || threadID || !emptyChat) && (
                <Button type="button" variant="ghost" size="sm" onClick={() => selectThread("")} disabled={pending} aria-label="New chat" title="New chat">
                  <Plus aria-hidden="true" />
                  <span className="hidden lg:inline">New chat</span>
                </Button>
              )}
              <span className="hidden max-w-56 truncate font-mono text-[0.6875rem] text-muted-foreground xl:inline" title={providerLabel}>{providerLabel}</span>
              <AgentStatusAction status={status} />
            </div>
          </div>
          <div className="min-h-0 min-w-0 overflow-hidden">
            {documentRef && status?.documents_enabled && (
              <DocumentSheet key={threadID} target={documentRef} writable={status.documents_writable}
                onClose={() => setDocumentRef(null)}
                onSelect={ready && !pending && canAttach && !mention ? attachSelection : undefined} />
            )}
            {threadsEnabled && railSlot && <InRail>{threadList}</InRail>}
            <InspectorSplit inspector={inspection && desktop &&
              <AgentInspector inspection={inspection} onClose={() => setInspection(null)} />}>
              {chatSurface}
            </InspectorSplit>
            {!desktop && <Sheet open={Boolean(inspection)} onOpenChange={(open) => !open && setInspection(null)}>
              <SheetContent side="right" className="w-[min(96vw,42rem)] p-0 sm:w-[42rem]">
                <SheetHeader className="sr-only">
                  <SheetTitle>Agent result inspector</SheetTitle>
                  <SheetDescription>Explore the data and actions behind this answer.</SheetDescription>
                </SheetHeader>
                <AgentInspector inspection={inspection} onClose={() => setInspection(null)} compact />
              </SheetContent>
            </Sheet>}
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

export function ThreadList({ threads, profiles = [], activeID, ownerRef, atHome, onHome, onSelect, onSelectProfile, onNewBot, disabled }) {
  const home = threads.find((thread) => thread.is_home && thread.owner_ref === ownerRef);
  const groups = groupThreadsByAgent(threads.filter((thread) => !thread.is_home), profiles);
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
        <h2 className="hud-label px-2.5 pb-1 pt-1">Chats</h2>
        {onHome && (
          <RowButton onClick={onHome} disabled={disabled} aria-current={atHome ? "page" : undefined}
            title="Your ongoing conversation with the primary bot"
            className="flex rounded-full px-2.5 py-1.5 text-sm font-medium text-muted-foreground hover:text-foreground disabled:opacity-60 aria-[current=page]:bg-accent aria-[current=page]:text-heading">
            <Bot aria-hidden="true" className="size-4" />
            <span className="flex-1">Home</span>
            {home?.active_run_id && <Spinner aria-label="Running" role="img" className="size-3.5 text-amber" />}
            {home?.unread && <UnreadDot />}
          </RowButton>
        )}
        {personal.length > 0 && (
          <ThreadItems threads={personal} activeID={activeID} onSelect={onSelect} disabled={disabled} />
        )}
      </section>
      {routines.length > 0 && (
        <section aria-label="From routines" className="grid grid-cols-[minmax(0,1fr)] gap-0.5">
          <h2 className="hud-label flex items-center gap-1.5 px-2.5 pb-1 pt-1">
            <Repeat aria-hidden="true" className="size-3" />
            From routines
            <span className="ml-auto font-normal normal-case tracking-normal">{routineUnread > 0 ? `${routineUnread} unread` : routines.length}</span>
          </h2>
          <ThreadItems threads={visibleRoutines} activeID={activeID} onSelect={onSelect} disabled={disabled} routine />
          {visibleRoutines.length < routines.length && (
            <RowButton onClick={() => setShowAllRoutines(true)} className="flex gap-1.5 rounded-full px-2.5 py-1.5 text-xs font-medium text-muted-foreground hover:text-foreground">
              <ChevronDown aria-hidden="true" className="size-3.5" />
              Show {routines.length - visibleRoutines.length} more
            </RowButton>
          )}
        </section>
      )}
      <section aria-label="Bots" className="grid grid-cols-[minmax(0,1fr)] gap-0.5">
        <div className="flex items-center justify-between gap-2 pb-1 pl-2.5 pt-1">
          <h2 className="hud-label">Bots</h2>
          {onNewBot && (
            <Button type="button" variant="ghost" size="icon-xs" className="text-muted-foreground" onClick={onNewBot} disabled={disabled} aria-label="New bot" title="New bot">
              <Plus aria-hidden="true" />
            </Button>
          )}
        </div>
        {agents.map((group, index) => (
          <div key={group.profile.id} className="grid gap-0.5">
            <RowButton
              disabled={disabled}
              onClick={() => onSelectProfile?.(group.profile)}
              aria-current={group.threads.some((thread) => thread.id === activeID) ? "true" : undefined}
              data-tone={["blue", "teal", "amber", "violet"][index % 4]}
              className={cn(
                "flex gap-2.5 rounded-full px-2.5 py-1.5 text-sm text-muted-foreground hover:text-foreground disabled:opacity-60 aria-[current=true]:text-heading",
                group.threads.length === 1 && group.threads[0].id === activeID ? "font-bold" : "font-medium",
              )}
            >
              <span aria-hidden="true" className="tone-tile w-4 text-xs font-bold">{group.profile.icon || group.profile.name.slice(0, 1).toUpperCase()}</span>
              <span className="min-w-0 flex-1 truncate">{group.profile.name}</span>
              {!group.profile.mine && <span className="shrink-0 text-xs font-normal text-muted-foreground">team</span>}
              {group.unread && <UnreadDot />}
            </RowButton>
            {group.threads.some((thread) => !thread.id.startsWith("th_home_")) && (
              <ThreadItems threads={group.threads.filter((thread) => !thread.id.startsWith("th_home_"))} activeID={activeID} onSelect={onSelect} disabled={disabled} nested />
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
          <RowButton
            disabled={disabled}
            onClick={() => onSelect(thread.id)}
            aria-current={thread.id === activeID ? "page" : undefined}
            title={thread.title || undefined}
            className={cn(
              "flex rounded-full px-2.5 py-1.5 text-sm hover:text-foreground disabled:opacity-60",
              thread.id === activeID ? "bg-accent font-medium text-heading" : "text-muted-foreground",
              thread.unread && "text-foreground",
            )}
          >
            <span className="min-w-0 flex-1 truncate">{threadLabel(thread, routine)}</span>
            {thread.active_run_id && <Spinner aria-label="Running" role="img" className="size-3.5 text-amber" />}
            {thread.unread && <UnreadDot />}
          </RowButton>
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

// A reload can add recent replies while the reader is looking at older
// pages. Keep a contiguous window and leave any gap to the page cursors.
function mergeLatest(current, fresh) {
  const olderWindow = current.hasNewer || current.messages.at(-1)?.seq < fresh[0].seq - 1;
  const bySequence = new Map(fresh.map((row) => [row.seq, row]));
  const previous = current.messages.filter((row) => row.seq);
  if (olderWindow) {
    return { ...current, hasNewer: true, messages: previous.map((row) => bySequence.get(row.seq) ?? row) };
  }
  const combined = [...previous.filter((row) => row.seq < fresh[0].seq), ...fresh];
  return { ...current, atStart: current.atStart && combined.length <= threadWindowSize, messages: combined.slice(-threadWindowSize) };
}

// messagesFromThread maps stored thread messages onto chat messages.
function messagesFromThread(thread) {
  return (thread?.messages || []).map((message) => {
    const date = new Date(message.created_at ?? "");
    const knownDate = Number.isFinite(date.getTime());
    return {
      id: message.id,
      day: knownDate ? transcriptDate.format(date) : undefined,
      time: knownDate ? transcriptTime.format(date) : undefined,
      createdAt: knownDate ? date.toISOString() : undefined,
      // Only stored messages can be rated: feedback names the server's id.
      serverID: message.id,
      seq: message.seq,
      runID: message.run_id,
      threadID: thread.id,
      channel: thread.channel,
      role: message.role,
      speakerID: message.speaker_id,
      content: message.role === "assistant" && message.response ? displayAnswer(message.response) || message.content : message.content,
      status: message.status || undefined,
      response: message.response,
    };
  });
}

function matchBotMention(text, profiles) {
  if (!text?.startsWith("@")) return null;
  const prefix = text.toLowerCase();
  const matches = profiles.filter(profile => prefix.startsWith("@" + profile.name.toLowerCase() + " "));
  return matches.length === 1 ? matches[0] : null;
}

function messageSpeaker(message, profilesByID) {
  if (message.speakerID === "event") return { name: "Automation" };
  if (message.role === "user") return { name: "You", icon: "Y", user: true };
  if (message.speakerID?.startsWith("primary_")) return primarySpeaker;
  if (message.speakerID) return profilesByID.get(message.speakerID) || { name: "Unavailable agent" };
  return message.speaker || unknownSpeaker;
}

function SpeakerAvatar({ speaker }) {
  return (
    <MessageAvatar aria-hidden="true" className={cn("size-7 rounded-lg sm:size-8", speaker.user ? "bg-secondary" : "bg-accent")}>
      {speaker.icon || <Bot className="size-4" />}
    </MessageAvatar>
  );
}

function SpeakerName({ speaker, time, createdAt }) {
  return (
    <MessageHeader className="flex-wrap gap-x-2 gap-y-0.5">
      <span>{speaker.name}</span>
      {time && <time className="whitespace-nowrap text-xs font-normal text-muted-foreground" dateTime={createdAt}>{time}</time>}
    </MessageHeader>
  );
}


function RunSources({ threadID, runID }) {
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const { data, isPending, isError, refetch } = useQuery({
    queryKey: ["thread-run-audit", identityKey, threadID, runID],
    queryFn: () => fetchRunAudit(threadID, runID),
    gcTime: 0,
    retry: false,
  });
  // The stream can complete a moment before the terminal store update.
  const waiting = ["running", "cancel_requested"].includes(data?.status);
  React.useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(refetch, 750);
    return () => clearTimeout(timer);
  }, [waiting, data, refetch]);
  if (isPending) return <p role="status">Loading sources…</p>;
  if (isError) return <div role="alert">Couldn’t load sources. <Button variant="outline" size="sm" onClick={() => refetch()}>Try again</Button></div>;
  if (waiting) return <p role="status">Waiting for the run to finish…</p>;
  const audit = data?.execution_audit;
  if (!audit) return <p className="text-sm text-muted-foreground">No execution audit is available for this reply.</p>;
  const history = audit.inputs?.prior_runs?.length || audit.inputs?.other_history;
  return (
    <div className="grid gap-4 text-sm">
      {data.total_tokens > 0 && <p className="text-muted-foreground">This run used {data.total_tokens.toLocaleString()} tokens.</p>}
      {audit.coverage === "partial" && <p role="status" className="text-muted-foreground">Some source details are unavailable.</p>}
      {audit.coverage === "complete" && audit.queries.length === 0 && <p>No new queries ran during this turn.</p>}
      {history && <p className="text-muted-foreground">The agent received earlier messages from this thread.</p>}
      <ContextInspector audit={audit} />
      {audit.inputs?.operating?.reporting && <p className="text-muted-foreground">
        Reporting calendar · {audit.inputs.operating.reporting.local} · {audit.inputs.operating.reporting.zone} · Week starts {audit.inputs.operating.reporting.week_start}
        {audit.inputs.operating.reporting.currency_target && " · Reporting target " + audit.inputs.operating.reporting.currency_target}
      </p>}
      {audit.inputs?.operating?.access_label && <p className="text-muted-foreground">
        Access label · {audit.inputs.operating.access_label.name} · Settings revision {audit.inputs.operating.access_label.revision} · Profile revision {audit.inputs.operating.access_label.profile_revision}
      </p>}
      {audit.inputs?.operating?.organization && <p className="text-muted-foreground">
        Organization profile · {audit.inputs.operating.organization.name || "This account"} · Revision {audit.inputs.operating.organization.revision}
      </p>}
      {audit.inputs?.supplied && <p className="text-muted-foreground">The agent received additional context for this turn.</p>}
      {audit.queries.map((query, index) => (
        <section key={index} className="grid min-w-0 gap-2">
          <h3 className="font-medium">{query.op === "mutation" ? "Mutation" : "Query"} {index + 1}
            {query.dry_run && " · Preview"}{query.failed && " · Failed"}
          </h3>
          {query.failed && !query.fragments?.length && !query.partial && <p className="text-muted-foreground">No source request was recorded.</p>}
          {query.fragments?.map((fragment, i) => (
            <div className="grid gap-2 border-l-2 pl-3" key={i}>
              <div className="flex flex-wrap items-center gap-2">
                <span className="break-all font-mono font-medium">{fragment.source}</span>
                {fragment.direct > 0 && <Badge variant="outline">{fragment.direct} direct</Badge>}
                {fragment.cached > 0 && <Badge variant="outline">{fragment.cached} cached</Badge>}
                {fragment.failed > 0 && <Badge variant="outline">{fragment.failed} failed</Badge>}
              </div>
              {fragment.uses?.map((use, j) => (
                <div key={j} className="grid gap-1 break-words">
                  <div><code>{[use.schema, use.table].filter(Boolean).join(".")}</code>
                    {use.path && use.path.join(".") !== use.table && <span> as <code>{use.path.join(".")}</code></span>}
                    {use.mode === "write" && <Badge className="ml-2" variant="outline">Write</Badge>}
                  </div>
                  <ul className="text-xs text-muted-foreground">
                    {use.columns?.map((col, k) => (
                      <li key={k} className="break-all font-mono">
                        {col.aggregate ? `${col.aggregate}(${col.name})` : col.name}
                        {col.as && ` as ${col.as}`}{col.via && <span className="font-sans"> · {col.via}</span>}
                      </li>
                    ))}
                  </ul>
                </div>
              ))}
            </div>
          ))}
        </section>
      ))}
    </div>
  );
}

export function AgentInspector({ inspection, onClose, compact = false }) {
  const response = inspection?.response || {};
  const delegations = responseDelegations(response);
  const payloads = React.useMemo(() => [
    { id: "sources", label: "Sources", value: inspection?.runID && inspection?.threadID },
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
  ].filter((item) => hasValue(item.value)), [response, delegations, inspection?.threadID, inspection?.runID]);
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
          <TabsList aria-label="Result details" className="scrollbar-none h-auto max-w-full justify-start overflow-x-auto border-0 bg-transparent p-0 shadow-none">
            {payloads.map((item) => <TabsTrigger key={item.id} value={item.id} className="shrink-0">{item.label}{item.id !== "sources" && <span className="font-mono text-[0.625rem] font-normal text-muted-foreground">{payloadSummary(item.value)}</span>}</TabsTrigger>)}
          </TabsList>
        </Tabs>
      )}
      <div className="min-h-0 overflow-auto p-4">
        {selected ? (
          selected.id === "sources" ? (
            <RunSources threadID={inspection.threadID} runID={inspection.runID} />
          ) : selected.id === "actions" && Array.isArray(selected.value) ? (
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
  const showQuery = typeof action?.args?.query === "string" && action.args.query.trim() &&
    (action.tool === "execute_graphql" || /^(?:query\b|mutation\b|subscription\b|\{)/.test(action.args.query.trim()));
  const { query, ...otherArgs } = action?.args || {};
  const details = showQuery ? (Object.keys(otherArgs).length ? otherArgs : null) : action?.args;
  return (
    <li className={cn("grid gap-1", className)}>
      <div className="flex items-center justify-between gap-3"><span className="font-mono text-sm font-medium">{action?.tool || `Action ${index + 1}`}</span><StatusPill status={action?.status || "completed"} /></div>
      {showQuery && <GraphQLBlock value={query} editable />}
      {details && <pre className="overflow-auto whitespace-pre-wrap break-words rounded-md bg-accent p-3 text-xs leading-5"><code>{JSON.stringify(details, null, 2)}</code></pre>}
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

function EmptyAgentState({ status, bot, onSelectPrompt }) {
  return (
    <div className="flex items-center justify-center py-6 md:py-12">
      <div className="grid w-full min-w-0 max-w-2xl grid-cols-[minmax(0,1fr)] justify-items-center gap-6 text-center">
        <div className="grid min-w-0 max-w-full justify-items-center gap-4">
          {bot?.icon ? <span aria-hidden="true" className="text-5xl">{bot.icon}</span> : <BrandMark large className="mb-3" />}
          <h2 className="font-display text-[2rem] leading-tight md:text-[2.75rem]">
            {status.ready ? (bot ? "Ask " + bot.name : "Ask about your data") : "The agent is off"}
          </h2>
          {status.ready && <p className="max-w-md text-[0.9375rem] leading-6 text-muted-foreground">{bot?.description || bot?.goals || "It writes the query, your database runs it, and you get the answer with the work shown."}</p>}
        </div>
        {!status.ready ? (
          <div className="w-full max-w-md text-left"><AgentUnavailableAlert status={status} /></div>
        ) : (
          <div className="flex w-full flex-wrap justify-center gap-2 text-left">
            {starterPrompts(bot?.starters?.length ? bot.starters : status.starters).map((prompt, index) => {
              const tones = ["warm", "blue", "amber", "teal"];
              return (
                <RowButton
                  key={prompt.label}
                  data-tone={tones[index % tones.length]}
                  onClick={() => onSelectPrompt(prompt.text)}
                  className="group flex min-h-(--target) gap-3 rounded-xl border border-input bg-raised px-3 py-2 text-[0.9375rem] text-foreground hover:border-brand hover:bg-card sm:w-auto"
                >
                  <span aria-hidden="true" className="tone-dot size-7">
                    {index === 0 ? <Sparkles className="size-4" /> : <MessageSquareText className="size-4" />}
                  </span>
                  <span className="min-w-0 [overflow-wrap:anywhere]">{prompt.text}</span>
                </RowButton>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}

export function ThinkingMessage({ actions = [], text = "", speaker = unknownSpeaker }) {
  const entries = groupActionsByDelegate(actions);
  return (
    <Message role="assistant" align="start" className="gap-2 sm:gap-3">
      <SpeakerAvatar speaker={speaker} />
      <MessageContent>
        <SpeakerName speaker={speaker} />
        <Marker status="loading" label={text ? "writing" : "working"} />
        {entries.length > 0 && (
        <Bubble variant="muted" className="w-fit max-w-full">
          <BubbleContent>
            <ol className="timeline font-mono text-xs text-muted-foreground">
              {entries.map((entry, index) => entry.kind === "question" ? (
                <li key={`question-${entry.delegate}`} data-state={questionRunning(entry.status) ? "current" : questionFailed(entry.status) ? "error" : "done"} className="grid gap-1">
                  <div className="flex items-start gap-2 font-sans text-foreground">
                    <QuestionStatusIcon status={entry.status} />
                    <span className="min-w-0 break-words">{entry.question || `Question ${entry.delegate}`}</span>
                  </div>
                  {entry.status === "error" && entry.error && <p className="font-sans text-destructive">{entry.error}</p>}
                  {entry.actions.length > 0 && (
                    <ol className="timeline timeline-nested">
                      {entry.actions.map((action, actionIndex) => (
                        <TrailAction key={`${entry.delegate}-${action.index}-${action.tool}`} action={action} current={questionRunning(entry.status) && actionIndex === entry.actions.length - 1} />
                      ))}
                    </ol>
                  )}
                </li>
              ) : (
                <TrailAction key={`${entry.action.index}-${entry.action.tool}`} action={entry.action} current={index === entries.length - 1} />
              ))}
            </ol>
          </BubbleContent>
        </Bubble>
        )}
        {text && (
          <Bubble variant="ghost" align="start" className="max-w-full overflow-hidden" aria-label="Reply so far">
            <BubbleContent>
              <MarkdownContent value={text} className={transcriptProse} />
            </BubbleContent>
          </Bubble>
        )}
      </MessageContent>
    </Message>
  );
}

// TrailAction is one step on the timeline: done steps are hollow dots, the
// step in progress is a solid one, a failed step is red.
function TrailAction({ action, current = false }) {
  const state = action.status === "error" ? "error" : current ? "current" : "done";
  return (
    <li data-state={state} className={cn(state === "current" && "text-foreground", state === "error" && "text-destructive")}><span className="block truncate">{actionLabel(action)}</span></li>
  );
}

// The timeline dot shows a question's state; this names it for screen readers.
function QuestionStatusIcon({ status }) {
  const label = questionRunning(status) ? "Running" : questionFailed(status) ? "Failed" : "Done";
  return <span className="sr-only" aria-label={label} role="img" />;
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
      // Replace the matching live step with its outcome. Repeated calls to
      // the same operation still get separate entries.
      if (action.summary?.connector && action.status !== "running") {
        const step = entries.find(entry => entry?.action?.tool === action.tool && entry.action.status === "running");
        if (step) {
          step.action = action;
          continue;
        }
      }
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
  if (action.summary?.connector) {
    const status = { running: "Checking", answered: "Completed", error: "Failed", needs_approval: "Awaiting approval" }[action.status];
    return [status, connectorLabel(action.summary)].filter(Boolean).join(" · ");
  }
  if (action.tool === "remember") return "Save memory";
  if (action.tool === "follow_up") return "Schedule follow-up";
  if (action.tool === "draft_blueprint_from_check") return "Draft Blueprint from verified count";
  if (action.tool === "draft_recurring_blueprint") return "Draft recurring Blueprint";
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
        <SheetTrigger as={Button} type="button" variant="ghost" size="sm" aria-label="Details" title="Details">
          <Info aria-hidden="true" />
          <span className="hidden lg:inline">Details</span>
        </SheetTrigger>
        <SheetContent side="right" className="grid w-[min(92vw,28rem)] grid-rows-[auto_1fr] sm:w-[28rem]">
          <SheetHeader>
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
        <StatusRow label="API key" value={status.api_key_configured ? `set · ${status.api_key_env || "OPENAI_API_KEY"}` : `missing · ${status.api_key_env || "OPENAI_API_KEY"}`} />
        <StatusRow label="Model" value={[status.provider, status.model].filter(Boolean).join(" / ") || "openai"} />
        <StatusRow label="Endpoint" value={status.endpoint || "/api/v1/agent"} />
        {status.mcp_tool && <StatusRow label="MCP tool" value={status.mcp_tool} />}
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

// AgentUnavailableAlert guides users to the model setup step when available.
export function AgentUnavailableAlert({ status }) {
  const { bootstrap } = useConsole();
  const missingKey = status?.api_key_configured === false;
  if (missingKey && setupState(bootstrap).needsModel) {
    const isAdmin = Boolean(bootstrap?.manage) || (!bootstrap?.account_directory && bootstrap?.identity?.role === "admin");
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
      <AlertTitle>{missingKey ? "Agent key is missing" : "Agent status unavailable"}</AlertTitle>
      <AlertDescription>
        {missingKey ? (
          <>Set <code>{status?.api_key_env || "OPENAI_API_KEY"}</code> in the environment DeepORG runs in.</>
        ) : (
          <>Check the connection to DeepORG and try again.</>
        )}
      </AlertDescription>
    </Alert>
  );
}

function ChatMessage({ message, speaker, mention, connectionCard, onDocument, onSelection, onSaveDocument, reviewQuery, reviewRoutes, rankings, pending, onPinTask, onInspect, onApprovalDecided, olderPage, rating, onRate, onMetric, onChooseTeam }) {
  const isUser = message.role === "user";
  const response = message.response;
  const hasRun = !isUser && message.runID && message.threadID;
  const mentionEnd = mention ? mention.name.length + 1 : 0;
  const inspect = (item) => onInspect({ ...item, runID: message.runID, threadID: message.threadID });
  return (
    <Message role={message.role} align="start" className="gap-2 sm:gap-3">
      <SpeakerAvatar speaker={speaker} />
      <MessageContent className="gap-1.5">
        <SpeakerName speaker={speaker} time={message.time} createdAt={message.createdAt} />
        <Bubble variant={isUser ? "secondary" : "ghost"} className={cn("max-w-full overflow-hidden", isUser ? "w-fit self-start" : "w-full")}>
          <BubbleContent className={!isUser ? "w-full" : undefined}>
            {isUser ? (
              <div className="max-w-[68ch] whitespace-pre-wrap break-words">
                {mentionEnd > 0 && <span className="font-semibold underline decoration-muted-foreground/50 underline-offset-2">{message.content.slice(0, mentionEnd)}</span>}
                {message.content.slice(mentionEnd)}
              </div>
            ) : <MarkdownContent value={message.content} className={transcriptProse} />}
          </BubbleContent>
        </Bubble>
        {(response || hasRun) && (
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <Marker status={response?.status || message.status || "answered"} />
              {hasRun && <Button type="button" variant="ghost" size="sm" onClick={() => inspect({ response, tab: "sources", title: "Run details" })}>Sources queried</Button>}
              {response && <ResponseSummaryBadges response={response} onInspect={inspect} />}
            </div>
            {!isUser && <CopyButton text={message.content} label="Copy answer" copiedLabel="Copied answer" />}
          </div>
        )}
        {!isUser && response && <CapabilitySummary response={response} />}
        {!isUser && message.serverID && message.threadID && response?.plan_review && <PlanReview thread={message.threadID} message={message.serverID} />}
        {!isUser && message.serverID && response?.blueprint_check && (
          <Button as={Link} variant="outline" size="sm" to={"/user/blueprints?check=" + encodeURIComponent(response.blueprint_check)}>Draft with Blueprint Agent</Button>
        )}
        {!isUser && response?.blueprint_draft && (response.blueprint_draft.recurring
          ? <ChatRecurringBlueprint key={message.serverID || message.id} thread={message.threadID} message={message.serverID} />
          : <ChatBlueprintDraft key={response.blueprint_draft.review} draft={response.blueprint_draft} />)}
        {!isUser && connectionCard}
        {!isUser && response?.permission_reviews?.map((review, index) => (
          review.resume || (review.draft && review.review && !review.panel_action)
            ? <ChatPermissionReview key={index} slot={index} thread={message.threadID} message={message.serverID} />
            : review.title && <PermissionReview key={index} review={review} />
        ))}
        {!isUser && response?.display?.length > 0 && <AnswerDisplays hints={response.display} />}
        {!isUser && onDocument && response?.report_schedule && (
          <Button type="button" variant="outline" onClick={() => onDocument({
            ...response.report_schedule, schedulePlan: response.report_schedule,
          })}>Review schedule</Button>
        )}
        {!isUser && onDocument && response?.document && (
          <ThreadDocument target={response.evidence?.document_capture
            ? { ...response.document, capture: response.evidence.document_capture }
            : response.document} onOpen={onDocument}/>
        )}
        {!isUser && onDocument && response?.document_selection && (
          <div className="grid w-full min-w-0 gap-1">
            <ThreadDocument target={response.document_selection} onOpen={onDocument}/>
            {onSelection && <Button className="justify-self-start" type="button" variant="ghost" size="sm" onClick={()=>onSelection({...response.document_selection,edit:false})}>Ask again</Button>}
          </div>
        )}
        {!isUser && onSaveDocument && !response?.document_selection && !response?.document && response?.status === "answered" && (
          <Button type="button" variant="ghost" size="sm" onClick={onSaveDocument}>Save as document</Button>
        )}
        {response?.status === "needs_approval" && response.approval && (
          isOrdinaryApprovalID(response.approval.id) && !response.approval.preview?.kind && message.threadID && (!message.channel || message.channel === "web")
            ? <ChatDataApproval approval={response.approval} thread={message.threadID} message={message.serverID} onDecided={olderPage ? undefined : onApprovalDecided} />
            : <ApprovalCard approval={response.approval} onDecided={onApprovalDecided} />
        )}
        {response && <NoticeList notices={response.notices} onPinTask={onPinTask} />}
        {/* With no answer the errors already are the message, so they are not repeated. */}
        {hasValue(response?.answer) && response?.errors?.length > 0 && <NoticeFrame title="Agent errors" message={response.errors.map((error) => error.message).filter(Boolean).join(" · ")} variant="destructive" />}
        {!isUser && onMetric && Array.isArray(response?.evidence?.metric_suggestions) && (
          <ChatMetricSuggestions ids={response.evidence.metric_suggestions} />
        )}
        {!isUser && onChooseTeam && Array.isArray(response?.evidence?.metric_choices) && (
          <ChatTeamChoices choices={response.evidence.metric_choices} onChoose={onChooseTeam} />
        )}
        {!isUser && message.serverID && reviewQuery && response?.review?.id &&
          <ChatReview key={response.review.id} query={reviewQuery} rankings={rankings} proposal={response.review} messageID={message.serverID} routes={reviewRoutes} pending={pending} />}
        {!isUser && message.serverID && onRate && !response?.evidence?.metric_suggestions && !response?.evidence?.metric_choices && !failedResponse(response) && <AnswerFeedback messageID={message.serverID} rating={rating} onRate={onRate} onMetric={onMetric} learned={response?.evidence?.personal_metric} />}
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
        <Button size="inline" variant="ghost" type="button" className="block max-w-48 truncate rounded-md px-2 py-1 text-xs text-muted-foreground" title={response.trace_id} onClick={() => onInspect({ response, tab: hasValue(response.trace) ? "trace" : "usage", title: "Run details" })}>
          trace {response.trace_id}
        </Button>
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
        <Button as={Link} variant="ghost" size="sm" to={`/user/tasks?task_id=${encodeURIComponent(taskID)}`}>Open trail</Button>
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
        <Button as={Link} variant="link" size="sm" className="h-auto p-0" to="/user/watches">Open watches</Button>
      </NoticeFrame>
    );
  }
  if (kind === "watch_events_unseen") {
    return (
      <NoticeFrame title={`${notice.count || "New"} unseen watch ${notice.count === 1 ? "event" : "events"}`}>
        <Button as={Link} variant="link" size="sm" className="h-auto p-0" to="/user/watches">Open watch inbox</Button>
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
          <Button as={Link} variant="link" size="sm" className="h-auto p-0" to={`/user/tasks?task_id=${encodeURIComponent(taskIDs[0])}`}>View trail</Button>
        )}
      </NoticeFrame>
    );
  }
  if (kind === "task_verify_failed") {
    return (
      <NoticeFrame title="Task verification failed" message={notice.message} variant="destructive">
        <div className="flex flex-wrap gap-2">
          {taskIDs.map((taskID) => (
            <Button as={Link} key={taskID} variant="link" size="sm" className="h-auto p-0" to={`/user/tasks?task_id=${encodeURIComponent(taskID)}`}>Inspect {shortID(taskID)}</Button>
          ))}
        </div>
      </NoticeFrame>
    );
  }
  if (kind === "annotations_unshared") {
    return (
      <NoticeFrame title={`${notice.count || "Annotation"} ${notice.count === 1 ? "draft" : "drafts"} awaiting review`} message={notice.message}>
        <Button as={Link} variant="link" size="sm" className="h-auto p-0" to="/user/artifacts">Review</Button>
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

// Only a member's typed correction can seed a suggestion. Leave the
// transcript and message identifiers out of the community review.
function ChatContribution({ correction, close }) {
  const operator = useOperatorIdentity();
  const identity = operatorIdentityKey(operator);
  return <div className="grid w-full gap-2">
    <BusinessDefinitions key={identity} community identity={identity} account={operator.accountId}
      seed={{ category: "Terminology", meaning: correction.trim().replace(/\s+/g, " ") }} onClose={close} />
    <Button type="button" variant="ghost" size="sm" onClick={close}>Back to answer</Button>
  </div>;
}

export function AnswerFeedback({ messageID, rating, onRate, onMetric, learned }) {
  const [contributing, setContributing] = React.useState(false);
  const [correcting, setCorrecting] = React.useState(false);
  const [correction, setCorrection] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");
  const [metric, setMetric] = React.useState(null);
  const [undone, setUndone] = React.useState(false);
  const revision = metric ? metric.id : learned?.saved && learned.revision;

  async function updateDefinition(undo) {
    setError("");
    setSaving(true);
    try {
      const result = await onMetric(undo
        ? { action: "undo", id: revision }
        : { action: "learn", message_id: messageID, correction: correction.trim() });
      setMetric(undo ? null : result);
      setUndone(undo);
      setCorrecting(false);
      setCorrection("");
    } catch (failure) {
      setError(failure.message || "The definition couldn't be saved.");
    } finally {
      setSaving(false);
    }
  }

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

  if (contributing) return <ChatContribution correction={correcting ? correction : ""} close={() => setContributing(false)} />;
  const suggest = <Button type="button" variant="ghost" size="sm" disabled={saving} onClick={() => setContributing(true)}>Suggest knowledge</Button>;
  if (correcting) {
    return (
      <form
        aria-label="Correct this answer"
        className="grid w-full gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          if (!onMetric) void rate("down", correction.trim());
        }}
      >
        <Textarea
          aria-label="What should it have said?"
          placeholder="What should it have said?"
          value={correction}
          onChange={(event) => setCorrection(event.target.value)}
          className="min-h-16 text-sm"
        />
        {onMetric && <p className="text-xs text-muted-foreground">Remember a calculation just for your chats, such as “For MRR, use only active subscriptions.” Sending feedback shares the correction with admins.</p>}
        <div className="flex flex-wrap items-center gap-2">
          {suggest}
          {onMetric && <Button type="button" variant="secondary" size="sm" disabled={saving || !correction.trim()} onClick={() => updateDefinition(false)}>Remember for me</Button>}
          {onMetric
            ? <Button type="button" size="sm" variant="outline" disabled={saving} onClick={() => rate("down", correction.trim())}>Send feedback</Button>
            : <Button type="submit" size="sm" disabled={saving}>Send</Button>}
          <Button type="button" size="sm" variant="ghost" disabled={saving} onClick={() => setCorrecting(false)}>Cancel</Button>
          {error && <span role="alert" className="text-xs text-destructive">{error}</span>}
        </div>
      </form>
    );
  }
  return (
    <div className="-ml-1.5 flex flex-wrap items-center gap-1 text-xs text-muted-foreground" aria-label="Rate this answer">
      {onMetric && revision && !undone && <div className="flex w-full flex-wrap items-center gap-2 pl-1.5">
        <span role="status">{metric ? `${metric.name} is ${metric.value} · ${metric.calculation}` : "Personal definition saved."}</span>
        {metric?.unchanged ? <span>Already saved.</span> : (
          <Button type="button" size="sm" variant="ghost" disabled={saving} onClick={() => updateDefinition(true)}>Undo</Button>
        )}
        <a href="/user/memory" className="underline">View checks</a>
      </div>}
      {suggest}
      {undone && <span role="status" className="px-1.5">Definition undone.</span>}
      {error && <span role="alert" className="text-destructive">{error}</span>}
      {rating === "up" && <span className="px-1.5">Marked helpful.</span>}
      {rating === "down" && <span className="px-1.5">Marked wrong.</span>}
      <Button size="toolbar" variant="ghost" type="button" disabled={saving} className={cn("px-1.5 text-xs font-normal hover:text-foreground", rating === "up" && "text-success")} onClick={() => void rate("up")}>
        <ThumbsUp aria-hidden="true" className="size-3.5" />
        Helpful
      </Button>
      <Button size="toolbar" variant="ghost" type="button" disabled={saving} className={cn("px-1.5 text-xs font-normal hover:text-foreground", rating === "down" && "text-destructive")} onClick={() => setCorrecting(true)}>
        <ThumbsDown aria-hidden="true" className="size-3.5" />
        Wrong
      </Button>
    </div>
  );
}

function NoticeFrame({ title, message, children, variant = "default" }) {
  return (
    <div className="grid gap-2 rounded-2xl bg-card p-4 text-sm shadow-soft">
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
// (most recent 12), carrying each assistant turn's status.
function historyFromMessages(messages) {
  return messages
    .filter((message) => (message.role === "user" || message.role === "assistant") && typeof message.content === "string" && message.content.trim() !== "")
    .slice(-12)
    .map((message) => {
      const turn = { role: message.role, content: message.content };
      if (message.role === "assistant" && message.status) {
        turn.status = message.status;
      }
      return turn;
    });
}

function messageID() {
  if (typeof crypto !== "undefined" && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  return `${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

export default AgentChat;
