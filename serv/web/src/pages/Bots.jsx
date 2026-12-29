import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Link, useLocation, useNavigate, useSearchParams } from "@/app/router";
import { MessageSquareText, Plus, Search } from "@/components/icons";
import { useConsole } from "@/components/Layout/console-context";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { DataErrorState, EmptyState, LoadingState, PageHeader, Panel } from "../components/ui";
import { deleteProfile, listBots, listSkills, profileDefault, profilePublication } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import SkillPublisher from "./SkillPublisher";
import LeadExtensions, { useExtensions } from "./LeadExtensions";
import BotAccess from "./BotAccess";
import BotBuilder from "./BotBuilder";
import { BotDefinition, BotMemory, BotTests } from "./BotDetails";

const titles = { new: "New bot", conversation: "Save chat as bot", edit: "Edit bot", copy: "Duplicate bot", suggest: "Suggest an update" };

function audience(bot) {
  if (bot.target_ref) return "Draft update";
  if (bot.scope !== "team") return "Personal";
  if (bot.bot_scope === "team") return "Team";
  if (bot.bot_scope === "organization" || bot.visibility === "account") return "Organization";
  return "Shared";
}

function ChatLink({ bot }) {
  return (
    <Button size="sm" as={Link} to={"/user/agent?bot=" + encodeURIComponent(bot.id)}>
      <MessageSquareText />Start chat
    </Button>
  );
}

function BotDirectory({ account, identityKey, userId, managed }) {
  const client = useQueryClient();
  const navigate = useNavigate();
  const location = useLocation();
  const [params] = useSearchParams();
  const botsQuery = useQuery({ queryKey: ["bot-directory", identityKey], queryFn: () => listBots(userId), staleTime: 0 });
  const extensions = useExtensions();
  const items = extensions.data?.extensions || [];
  const skillsQuery = useQuery({ queryKey: ["agent-skills", identityKey], queryFn: () => listSkills(userId) });
  const defaults = useQuery({ queryKey: ["profile-default", identityKey], queryFn: () => profileDefault(account) });
  const management = useQuery({
    queryKey: ["bot-publication", identityKey], queryFn: () => profilePublication(account), enabled: managed, staleTime: 0,
  });
  const bots = botsQuery.data || [];
  const skills = skillsQuery.data || [];
  const [filter, setFilter] = React.useState("All");
  const [search, setSearch] = React.useState("");
  const [panel, setPanel] = React.useState(() => {
    if (params.has("extensions") || (params.has("state") && (params.has("code") || params.has("error")))) return { mode: "extensions" };
    if (location.state?.draft && location.state.identityKey === identityKey) return { mode: "conversation", bot: location.state.draft };
    return params.has("new") ? { mode: "new" } : null;
  });
  const active = panel?.bot;
  const live = active?.target_ref && bots.find((row) => row.id === active.target_ref);
  const view = management.data;
  const published = view?.published || [];
  const reviewQueue = view?.recommendations || [];

  function refresh() {
    return Promise.all(["bot-directory", "agent-profiles", "profile-default", "bot-publication"].map((name) =>
      client.invalidateQueries({ queryKey: [name, identityKey] }),
    ));
  }

  function close() {
    setPanel(null);
    if (params.has("extensions") || params.has("state") || params.has("new") || location.state?.draft) navigate("/user/bots", { replace: true, state: null });
  }

  async function saved() {
    close();
    setFilter("All");
    setSearch("");
    await refresh();
  }

  const remove = useMutation({ mutationFn: deleteProfile, onSuccess: saved });
  const setDefault = useMutation({ mutationFn: (id) => profileDefault(account, id), onSuccess: refresh });
  const publication = useMutation({
    mutationFn: ({ action, bot, audiences }) => profilePublication(account, { action, id: bot.id, revision: bot.revision, audiences }),
    onSuccess: saved,
    onError: () => { void refresh(); },
  });

  function open(mode, bot, correction) {
    publication.reset();
    remove.reset();
    setPanel({ mode, bot, correction });
  }

  function publish(bot) {
    const previous = published.find((row) => row.id === (bot.target_ref || bot.id));
    open("publish", { ...bot, audiences: previous?.audiences ?? bot.audiences });
  }

  function command(action, bot, label) {
    return <Button size="sm" variant="outline" disabled={publication.isPending} onClick={() => publication.mutate({ action, bot })}>{label}</Button>;
  }

  function sharingButton(bot) {
    if (!bot.mine || !managed) return null;
    if (bot.status === "recommended") return command("withdraw", bot, "Withdraw recommendation");
    if (staleBase) return null;
    if (bot.scope === "team") return command("unpublish", bot, "Make personal");
    if (view?.can_publish) return <Button size="sm" onClick={() => publish(bot)}>Publish</Button>;
    return management.isSuccess && command("recommend", bot, "Recommend for sharing");
  }

  const selected = bots.filter((bot) => {
    if (filter === "Mine" && !bot.mine) return false;
    if (["Team", "Organization"].includes(filter) && audience(bot) !== filter) return false;
    return [bot.name, bot.description, bot.goals].join(" ").toLowerCase().includes(search.trim().toLowerCase());
  });
  const staleBase = live && String(live.revision) !== active.catalog_revision;
  const stale = panel?.mode === "publish" && (staleBase || ![...bots, ...published, ...reviewQueue].some(
    (row) => row.id === active.id && row.revision === active.revision,
  ));
  const error = setDefault.error || management.error || (!panel && publication.error);
  const filters = ["All", "Mine", "Team", "Organization"];
  if (view?.can_publish) filters.push("Review");

  return (
    <div className="grid gap-6">
      <PageHeader title="Bots" description="Choose a specialist for a chat or create one for your work."
        actions={<div className="flex flex-wrap gap-2">
          <Button variant="outline" onClick={() => open("access", bots.find((bot) => bot.id === defaults.data?.profile))}>Effective access</Button>
          <Button variant="outline" onClick={() => open("extensions")}>
            Skills and connectors
            {!!extensions.data?.reviews?.length && <span className="ml-1 rounded-full bg-muted px-2 py-0.5 text-xs">
              {extensions.data.reviews.length} to review
            </span>}
          </Button>
          <Button onClick={() => open("new")}><Plus />New bot</Button>
        </div>} />
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Browse bots">
          {filters.map((name) => <Button key={name} size="sm" variant={name === filter ? "secondary" : "ghost"}
            aria-pressed={name === filter} onClick={() => setFilter(name)}>
            {name}{name === "Review" && reviewQueue.length > 0 ? " (" + reviewQueue.length + ")" : ""}
          </Button>)}
        </div>
        <label className="flex min-w-0 flex-wrap items-center gap-2 text-sm text-muted-foreground">
          Default for new chats
          <select aria-label="Default bot" className="max-w-56 truncate rounded-lg border border-border bg-background p-2 text-foreground"
            disabled={!botsQuery.isSuccess || !defaults.isSuccess || setDefault.isPending}
            value={defaults.data?.profile || ""} onChange={(event) => setDefault.mutate(event.target.value)}>
            <option value="">No bot</option>
            {bots.filter((bot) => !bot.target_ref).map((bot) => <option key={bot.id} value={bot.id}>{bot.name}</option>)}
          </select>
        </label>
      </div>
      {defaults.error && <DataErrorState error={defaults.error} unavailableMessage="Couldn't load your default bot." />}
      {error && <p role="alert" className="text-sm text-destructive">{error.message}</p>}
      {filter === "Review" && view?.can_publish ? <>
        <Panel title="Recommended bots">
          {reviewQueue.length === 0 ? <EmptyState title="No recommendations to review" /> : reviewQueue.map((bot) => (
            <div key={bot.id} className="flex flex-wrap items-center justify-between gap-3 border-b border-border py-3 last:border-0">
              <span>{bot.icon} {bot.name}{bot.target_ref ? " · Update" : ""}</span>
              <div className="flex gap-2">
                {command("decline", bot, "Decline")}
                <Button size="sm" onClick={() => publish({ ...bot, status: "recommended" })}>Review</Button>
              </div>
            </div>
          ))}
        </Panel>
        <Panel title="Published bots">
          {!published.length && <EmptyState title="No published bots" />}
          {published.map((bot) => (
            <div key={bot.id} className="flex flex-wrap items-center justify-between gap-3 border-b border-border py-3 last:border-0">
              <span>{bot.name || "Restricted bot · " + bot.id.slice(-6)}</span>
              <div className="flex gap-2">
                {command("unpublish", bot, "Unpublish")}
                <Button size="sm" variant="outline" onClick={() => publish({ ...bot, mine: bots.some((row) => row.mine && row.id === bot.id) })}>Edit audience</Button>
              </div>
            </div>
          ))}
        </Panel>
      </> : <>
        <div className="relative max-w-md">
          <Search aria-hidden="true" className="absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input type="search" className="pl-9" value={search} placeholder="Search bots" aria-label="Search bots" onChange={(event) => setSearch(event.target.value)} />
        </div>
        {botsQuery.isLoading ? <LoadingState /> : botsQuery.error ? (
          <DataErrorState error={botsQuery.error} unavailableMessage="Couldn't load bots." />
        ) : selected.length === 0 ? <EmptyState title={bots.length ? "No matching bots" : "No bots yet"} /> : (
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {selected.map((bot, index) => (
              <article className="soft-card flex min-w-0 flex-col gap-4 p-5" key={bot.id} data-tone={["blue", "teal", "amber", "violet"][index % 4]}>
                <div className="flex min-w-0 items-center gap-3">
                  <span aria-hidden="true" className="ring-icon size-11 shrink-0 overflow-hidden text-xl">{bot.icon || bot.name.slice(0, 1)}</span>
                  <div className="min-w-0">
                    <h2 className="truncate font-semibold">{bot.name}</h2>
                    <p className="text-xs text-muted-foreground">
                      {audience(bot)}{bot.mine ? " · Yours" : ""}{bot.id === defaults.data?.profile ? " · Default" : ""}
                      {bot.status === "recommended" ? " · Awaiting review" : bot.status === "declined" ? " · Declined" : ""}
                    </p>
                  </div>
                </div>
                {(bot.description || bot.goals) && <p className="line-clamp-3 break-words text-sm text-muted-foreground">{bot.description || bot.goals}</p>}
                <div className="mt-auto flex flex-wrap items-center justify-between gap-2">
                  <Button size="sm" variant="outline" onClick={() => open("details", bot)}>Details</Button>
                  {bot.target_ref ? <Button size="sm" onClick={() => open("edit", bot)}>Edit draft</Button> : <ChatLink bot={bot} />}
                </div>
              </article>
            ))}
          </div>
        )}
      </>}
      <Sheet open={Boolean(panel)} onOpenChange={(isOpen) => { if (!isOpen) close(); }}>
        {panel && <SheetContent className="w-[min(94vw,37rem)] overflow-y-auto px-5 pb-0 sm:px-7">
          <SheetHeader className="mb-6 pr-10">
            <SheetTitle>{panel.mode === "access" ? "Effective access" : panel.mode === "extensions" ? "Skills and connectors" : titles[panel.mode] || active?.name || "Bot"}</SheetTitle>
            {panel.mode === "access" ? <SheetDescription className="sr-only">Check which skills and connectors you can use with a bot.</SheetDescription> : <SheetDescription className={active?.id ? "" : "sr-only"}>
              {active?.id ? (panel.mode === "details" && active.description ? active.description + " · " : "") + "Revision " + active.revision : panel.mode === "extensions" ? "Check access, manage connections and review recommendations." : "Configure this bot"}
            </SheetDescription>}
          </SheetHeader>
          {panel.mode === "access" && <BotAccess account={account} identityKey={identityKey} bots={bots}
            initialBot={active?.id} onManage={() => open("extensions")} />}
          {panel.mode === "extensions" && <LeadExtensions />}
          {titles[panel.mode] && <BotBuilder extensions={items} key={panel.mode} bot={active} mode={panel.mode} correction={panel.correction}
            skillsQuery={skillsQuery} onCancel={close} onSaved={saved} />}
          {panel.mode === "publish" && (
            <SkillPublisher key={active.id} kind="bot" skill={active}
              targets={(view?.targets || []).filter((target) => active.mine || target.id === account)} account={account}
              onPublish={(audiences) => publication.mutate({ action: "publish", bot: active, audiences })}
              onCancel={close} pending={publication.isPending} error={publication.error} stale={stale}>
              <BotDefinition extensions={items} bot={active} skills={skills} publishing />
              <BotTests account={account} bot={active} live={live} />
            </SkillPublisher>
          )}
          {panel.mode === "details" && <div className="grid gap-5 pb-8">
            <div className="flex flex-wrap gap-2">
              {!active.target_ref && <ChatLink bot={active} />}
              {!active.target_ref && <Button size="sm" variant="outline" onClick={() => open("access", active)}>Effective access</Button>}
              {active.mine && <Button size="sm" variant="outline" onClick={() => open("edit", active)}>Edit</Button>}
              <Button size="sm" variant="outline" onClick={() => open("copy", active)}>Duplicate</Button>
              {sharingButton(active)}
            </div>
            {publication.error && <p role="alert">{publication.error.message}</p>}
            {staleBase && <p role="alert">The published bot has changed. Start a fresh draft from the latest version before submitting another update.</p>}
            <BotDefinition extensions={items} bot={active} skills={skills} />
            <BotTests account={account} bot={active} live={live} />
            {!active.target_ref && <BotMemory bot={active} account={account} identityKey={identityKey}
              onSuggest={managed && active.scope === "team" ? (note) => open("suggest", active, note) : null} />}
            {active.mine && <div className="border-t border-border pt-3">
              <Button variant="ghost" className="text-destructive" size="sm" disabled={remove.isPending} onClick={() => {
                if (window.confirm("Delete " + active.name + (active.target_ref ? " draft?" : "?"))) remove.mutate(active.id);
              }}>{active.target_ref ? "Delete draft" : "Delete bot"}</Button>
              {remove.error && <p role="alert">{remove.error.message}</p>}
            </div>}
          </div>}
        </SheetContent>}
      </Sheet>
    </div>
  );
}

export default function Bots() {
  const identity = useOperatorIdentity();
  const { bootstrap } = useConsole();
  const key = operatorIdentityKey(identity);
  return <BotDirectory key={key} identityKey={key} account={identity.accountId} userId={identity.userId} managed={Boolean(bootstrap?.account_directory)} />;
}
