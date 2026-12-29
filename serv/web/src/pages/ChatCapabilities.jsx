import React from "react";
import { Link, useLocation, useNavigate } from "@/app/router";
import { Plug } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { botAction } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { AccessRow } from "./BotAccess";
import { beginConnectorSignIn, Connect, postExtension, useExtensions } from "./LeadExtensions";
import { capabilityTitle, connectionName, accessHealth, kindName, managers, scopes } from "./extensionAccess";

const managePath = "/user/bots?extensions=1";
const isShared = item => ["account", "installation"].includes(item.credential_scope);
const problem = item => item.health && !["healthy", "unchecked"].includes(item.health);
const setupSteps = { connect: "Connect", choose_tools: "Choose tools", sign_in: "Reconnect", tools_changed: "Reconnect" };

function useAccess(bot, enabled = true) {
  const identity = useOperatorIdentity();
  return useQuery({
    queryKey: ["lead-extensions", operatorIdentityKey(identity), "chat-access", bot || "default"],
    queryFn: () => botAction(identity.accountId, bot || "default", "access?chat=1"),
    enabled, staleTime: 0, retry: false,
  });
}

function Action({ item, open }) {
  if (item.kind !== "mcp") return null;
  if (item.reason === "managed_only" && item.scope === "personal") {
    return <Button type="button" size="sm" variant="outline" onClick={open}>Review recommendation</Button>;
  }
  if (isShared(item)) {
    if (item.reason !== "waiting_admin" && !problem(item)) return null;
    return item.manage
      ? <Button as={Link} size="sm" to={(item.credential_scope === "installation" ? "/admin/setup?extensions=1" : managePath) + "&connector=" + encodeURIComponent(item.id)}>Manage connection</Button>
      : <p>{managers[item.credential_scope]} manages this connection.</p>;
  }
  if (item.reason && !setupSteps[item.reason]) return null;
  return <Button type="button" size="sm" variant={item.reason || problem(item) ? "secondary" : "ghost"} onClick={open}>
    {setupSteps[item.reason || item.health] || (problem(item) ? "Check connection" : "View tools")}
  </Button>;
}

export function ChatCapabilities({ bot, name, onOpen }) {
  const [open, setOpen] = React.useState(false);
  const ref = React.useRef(null);
  const trigger = React.useRef(null);
  const id = React.useId();
  const query = useAccess(bot, open);
  React.useEffect(() => {
    if (!open) return;
    function close(event) {
      if (!ref.current?.contains(event.target)) setOpen(false);
    }
    document.addEventListener("pointerdown", close);
    document.addEventListener("focusin", close);
    return () => {
      document.removeEventListener("pointerdown", close);
      document.removeEventListener("focusin", close);
    };
  }, [open]);
  const groups = [[], [], []];
  for (const item of query.data?.items || []) {
    const needsAttention = setupSteps[item.reason] || ["waiting_admin", "managed_only"].includes(item.reason) || problem(item);
    groups[needsAttention ? 0 : item.reason ? 2 : 1].push(item);
  }
  return <div ref={ref} className="relative" onKeyDown={event => {
    if (event.key === "Escape" && open) { event.preventDefault(); setOpen(false); trigger.current?.focus(); }
  }}>
    <Button ref={trigger} type="button" size="sm" variant="ghost" aria-label="Capabilities" aria-expanded={open} aria-controls={open ? id : undefined}
      onClick={() => setOpen(!open)}><Plug aria-hidden="true" /><span className="hidden sm:inline">Capabilities</span></Button>
    {open && <section id={id} aria-label="Bot capabilities"
      className="absolute bottom-full left-0 z-30 mb-2 max-h-[min(55dvh,30rem)] w-[min(22rem,80vw)] overflow-auto overscroll-contain rounded-xl border border-border bg-raised p-4 text-sm shadow-lg">
      <header className="flex items-center justify-between gap-3">
        <h3 className="min-w-0 break-words font-semibold">{name || (bot ? "Custom bot" : "Primary bot")}</h3>
        <Link className="text-sm text-brand hover:underline" to={managePath}>Manage</Link>
      </header>
      {query.error ? <p role="alert">{query.error.message}</p> : query.isFetching ? <p>Checking access…</p> :
        !query.data?.items?.length ? <p>No capabilities available for this bot.</p> :
        groups.map((items, index) => {
          if (!items.length) return null;
          const heading = ["Needs attention", "Available", "Unavailable"][index] + " (" + items.length + ")";
          const rows = <ul>{items.map((item, i) => <AccessRow key={item.id || i} item={item} compact>
            {item.kind === "mcp" && <Action item={item} open={() => {
              setOpen(false);
              trigger.current?.focus();
              onOpen({ id: item.id, version: item.version, bot });
            }} />}
          </AccessRow>)}</ul>;
          return index === 2 ? <details key={index} className="mt-3"><summary className="cursor-pointer font-medium">{heading}</summary>{rows}</details>
            : <section key={index} className="mt-4"><h4 className={index ? "font-medium" : "font-medium text-warning"}>{heading}</h4>{rows}</section>;
        })}
    </section>}
  </div>;
}

// An old transcript can suggest a connector, never authorize it. Resolve the
// same definition and bot again before showing an action or starting sign-in.
function matched(query, request) {
  return !query.error && query.data?.items?.find(item => item.kind === "mcp" && item.id === request.id && item.version === request.version);
}

export function ConnectionCard({ request, name, onOpen, onContinue }) {
  const query = useAccess(request.bot);
  const item = matched(query, request);
  if (query.isFetching) return null;
  if (query.error) return <p role="alert">Couldn’t verify this connection. Check Capabilities.</p>;
  if (!item) return <p className="text-sm text-muted-foreground">This connection is no longer available here. Check Capabilities.</p>;
  const ready = !item.reason && !problem(item);
  return <section className="mt-2 grid gap-2 rounded-xl border border-border p-3 text-sm" aria-label="Connection for this answer">
    <p className="flex items-center gap-2 font-medium"><Plug className="size-4 shrink-0" />{item.name} · {name || "Primary bot"}</p>
    <p>{connectionName(item)}{ready ? " · Ready" : problem(item) ? " · " + accessHealth(item) : ""}</p>
    {item.reason === "waiting_admin" && <p>Waiting for an admin to finish setup or restore access.</p>}
    {item.reason && !setupSteps[item.reason] && item.reason !== "waiting_admin" && <p>Access changed. Check Capabilities before continuing.</p>}
    <div>{ready ? <Button type="button" size="sm" disabled={!onContinue} onClick={onContinue}>Continue in composer</Button>
      : <Action item={item} open={() => onOpen(request)} />}</div>
  </section>;
}

function ConnectionSetup({ request, thread, draft, onClose }) {
  const access = useAccess(request.bot);
  const directory = useExtensions();
  const identity = useOperatorIdentity();
  const client = useQueryClient();
  const [notice, setNotice] = React.useState(request.failed ? "Sign-in didn’t finish. Try again." : "");
  const current = matched(access, request);
  const item = directory.data?.extensions?.find(row => row.kind === "mcp" && row.id === request.id && row.version === request.version);
  const change = useMutation({
    mutationFn: input => postExtension(input, identity.accountId),
    onSettled: (_, error, input) => {
      delete input.token;
      if (error || input.action !== "authorize") return client.invalidateQueries({ queryKey: ["lead-extensions"] });
    },
  });
  if (access.error || directory.error) return <p role="alert">Couldn’t verify access. Close this panel and try again.</p>;
  if (access.isLoading || directory.isLoading) return <p>Checking access…</p>;
  const recommend = current?.reason === "managed_only" && item?.scope === "personal";
  if (change.isSuccess && change.variables.action === "recommend") {
    return <p role="status">Sent for account review. You can track your recommendation in <Link className="underline" to={managePath}>Capabilities</Link>.</p>;
  }
  if (!current || !item || isShared(item) || item.inactive || item.restricted || item.connection_locked ||
      (!recommend && (item.blocked || current.reason && !setupSteps[current.reason]))) {
    return <p role="alert">Access changed. Check <Link to={managePath} className="underline">Capabilities</Link> for the latest settings.</p>;
  }
  function act(action, fields) {
    setNotice("");
    change.mutate({ action, id: item.id, version: item.version, revision: item.revision, ...fields }, {
      onSuccess(reply, input) {
        if (input.action === "authorize") {
          beginConnectorSignIn(reply, input, identity.accountId, false, { identity: operatorIdentityKey(identity), thread, bot: request.bot });
        } else if (input.action === "select") {
          setNotice("Tool selection saved.");
        } else if (input.action === "connect") setNotice("Connected. Choose the tools to allow.");
      },
    });
  }
  return <fieldset disabled={change.isPending || access.isFetching || directory.isFetching} className="min-h-0 min-w-0 overflow-auto text-sm">
    <div className="grid min-w-0 gap-4">
      <div className="grid gap-1 break-words">
        <h3 className="font-semibold">{item.name}</h3>
        <p className="break-all text-muted-foreground">{item.url}</p>
        {item.scopes && <p>Requested permissions · {item.scopes}</p>}
      </div>
      {change.error && <p role="alert" className="text-destructive">{change.error.message}</p>}
      {notice && <p role="status">{notice}</p>}
      {recommend ? item.status === "recommended" ? <p>Waiting for an account admin to review your recommendation.</p> : <>
        <p>Send this connector to an account admin for review. Approval transfers management to the account and clears your connection. Your credentials stay private.</p>
        <Button onClick={() => act("recommend")}>Recommend for account</Button>
      </> : <>
        <p>Only you can use this connection. Your selected tools are available to {item.target === "default" ? "the primary bot" : item.target === "custom" ? "all custom bots" : item.target === "selected" ? "the custom bots that select this connector" : "all your bots"}.</p>
        {draft && item.auth === "oauth" && <p className="text-warning">Signing in leaves this page. Copy your unsent draft first.</p>}
        <Connect key={item.revision || "new"} chat item={item} act={act} />
      </>}
      <Button type="button" variant="outline" onClick={onClose}>Back to chat</Button>
    </div>
  </fieldset>;
}

export function useChatConnection(identity, thread, enabled, draft) {
  const location = useLocation();
  const navigate = useNavigate();
  const [request, setRequest] = React.useState(null);
  React.useEffect(() => {
    const incoming = location?.state?.connectorReturn;
    if (!incoming) return;
    navigate(location.pathname + location.search, { replace: true, state: null });
    if (incoming.identity === identity && incoming.thread === thread) setRequest(incoming);
  }, [location, identity, thread, navigate]);
  React.useEffect(() => {
    setRequest(prev => prev?.thread === thread ? prev : null);
  }, [thread]);
  const close = () => setRequest(null);
  return {
    open: item => setRequest({ ...item, thread }),
    panel: enabled && request && request.thread === thread && <Sheet open onOpenChange={close}>
      <SheetContent className="grid w-[min(92vw,27rem)] grid-rows-[auto_minmax(0,1fr)]">
        <SheetHeader>
          <SheetTitle>Connection</SheetTitle>
          <SheetDescription>Review access before you continue. No message will be sent automatically.</SheetDescription>
        </SheetHeader>
        <ConnectionSetup request={request} thread={thread} draft={draft} onClose={close} />
      </SheetContent>
    </Sheet>,
  };
}

export function connectorLabel({ connector, operation, credential_scope }) {
  return [connector, operation?.replace(/[_.-]+/g, " "), isShared({ credential_scope }) ? connectionName({ credential_scope }) : "Your connection"].filter(Boolean).join(" · ");
}

export function CapabilitySummary({ response }) {
  const items = [...(response.capability_usage || []), ...(response.skills || []).map(skill => ({ kind: "skill", name: skill.name }))].filter(item => item.name);
  if (!items.length) return null;
  const labels = [...new Set(items.map(capabilityTitle))];
  return <details className="min-w-0 text-xs text-muted-foreground">
    <summary className="cursor-pointer break-words hover:text-foreground">This turn · {labels.slice(0, 2).join(", ")}{labels.length > 2 ? " +" + (labels.length - 2) : ""}</summary>
    <ul className="grid gap-1 py-2">{items.map((item, index) => {
      const status = { answered: "Completed", error: "Failed", needs_approval: "Awaiting approval" }[item.status];
      const label = item.kind === "mcp" ? connectorLabel({ connector: item.name, operation: item.tool, credential_scope: item.credential_scope }) : capabilityTitle(item);
      return <li className="break-words" key={index}>{[label, kindName(item), scopes[item.scope], status || (item.kind === "skill" ? "Loaded" : "Provided as context")].filter(Boolean).join(" · ")}</li>;
    })}</ul>
  </details>;
}
