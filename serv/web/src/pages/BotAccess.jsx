import React from "react";
import { Select } from "@/components/ui/select";
import { useQuery } from "@/lib/query";
import { BookOpenText, Lock, Plug } from "@/components/icons";
import { Button } from "@/components/ui/button";
import { Link } from "@/app/router";
import { LoadingState } from "../components/ui";
import { botAction } from "../services/agent";
import { capabilityTitle, kindName, accessHealth, restrictions, connectionName, owners, scopes, targets } from "./extensionAccess";

const origins = { ...scopes, library: "Skills library" };
const appliesTo = { ...targets, on_demand: "On demand", pinned: "Pinned to this bot" };

const reasons = {
  memory_off: "Memory is off for this bot.",
  ...restrictions,
  missing_pin: "The bot owner selected an item that was removed or is outside your access.",
  shadowed_installation: "A setup admin already manages this name or server.",
  shadowed_account: "An account admin already manages this name or server.",
  reserved_name: "An admin manages a skill with this name.",
  label: "You can manage this item, but your access label excludes it.",
  default_only: "Only the primary bot can use this.",
  custom_only: "Choose a custom bot to use this.",
  not_selected: "The bot owner hasn’t selected this item.",
  connect: "Connect in Capabilities to get started.",
  choose_tools: "Choose tools in Capabilities.",
  waiting_admin: "An admin needs to finish connecting and choosing tools.",
  unavailable: "Unavailable with the current settings.",
};

export function AccessRow({ item, children, compact }) {
  const connector = item.kind === "mcp";
  const Icon = connector ? Plug : item.reason ? Lock : BookOpenText;
  const shared = item.credential_scope && owners[item.credential_scope];
  const tools = item.tool_count ? item.tool_count + (item.tool_count === 1 ? " tool" : " tools") : "";
  return (
    <li className="flex min-w-0 gap-3 border-b border-border py-3 last:border-0">
      <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
      <div className="min-w-0 space-y-1 break-words">
        <p className="font-medium">{capabilityTitle(item) || "Unavailable selection"}</p>
        {item.kind && <p className="text-xs text-muted-foreground">
          {[connector ? "MCP" : kindName(item), origins[item.scope], item.audience === "labels" && "Limited by access label", compact && item.target === "all" ? "All bots" : appliesTo[item.target]].filter(Boolean).join(" · ")}
        </p>}
        {connector && <p className="text-xs text-muted-foreground">
          {[shared, connectionName(item), tools, item.write_count && (item.write_count + (item.write_count === 1 ? " write requires approval" : " writes require approval")), accessHealth(item)].filter(Boolean).join(" · ")}
        </p>}
        {item.reason && !(children && ["connect", "choose_tools"].includes(item.reason)) && <p>{reasons[item.reason] || reasons.unavailable}</p>}
        {children}
      </div>
    </li>
  );
}

export default function BotAccess({ account, identityKey, bots, initialBot, onManage }) {
  const [id, setId] = React.useState(initialBot || "default");
  const options = bots.filter((bot) => !bot.target_ref);
  const missing = id !== "default" && !options.some((bot) => bot.id === id);
  const query = useQuery({
    queryKey: ["lead-extensions", identityKey, "access", id],
    queryFn: () => botAction(account, id, "access"),
    enabled: !missing, staleTime: 0, retry: false,
  });
  const items = query.data?.items || [];
  const groups = [
    ["Available", items.filter((item) => !item.reason)],
    ["Unavailable", items.filter((item) => item.reason)],
  ];
  return (
    <div className="grid gap-5 pb-7 text-sm">
      <label className="grid min-w-0 gap-2 font-medium">
        Preview access for
        <Select className="w-full"
          value={id} onChange={(event) => setId(event.target.value)}>
          <option value="default">Primary bot</option>
          {missing && <option value={id} disabled>Bot unavailable</option>}
          {options.map((bot) => <option key={bot.id} value={bot.id}>{bot.name}</option>)}
        </Select>
      </label>
      <p className="text-muted-foreground">This shows what you can use in a new web chat with your current access label. It checks saved settings without contacting providers.</p>
      {!missing && <Link to={"/user/agent?permissions=bot&for=" + encodeURIComponent(id)} className="justify-self-start underline">Ask about this bot’s access</Link>}
      <div aria-live="polite">
        {missing || query.error ? <p role="alert" className="text-destructive">{missing ? "This bot is no longer available." : query.error.message}</p>
          : query.isLoading ? <LoadingState />
          : !items.length ? <p>No capabilities are visible to you.</p>
          : groups.map(([heading, rows]) => rows.length > 0 && (
            <section key={heading} className="mb-5 last:mb-0">
              <h3 className="font-semibold">{heading} ({rows.length})</h3>
              <ul>{rows.map((item, index) => <AccessRow key={index} item={item} />)}</ul>
            </section>
          ))}
      </div>
      <Button className="justify-self-start" variant="outline" onClick={onManage}>Manage capabilities</Button>
    </div>
  );
}
