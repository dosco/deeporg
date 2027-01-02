import React from "react";
import { SearchField } from "@/components/ui";
import { Select } from "@/components/ui/select";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { useLocation, useNavigate } from "@/app/router";
import { BookOpenText, Plug, Lock, Plus, ChevronUp, ChevronDown } from "@/components/icons";
import { Badge } from "@/components/ui/badge";
import { CapabilityActivity, CapabilityControls, ServerPolicy, Health } from "./CapabilityControls";
import { CapabilityCatalog, KnowledgeInput } from "./CapabilityCatalog";
import { kindName, capabilityTitle, invalidToolNames, restrictions, healthLabels, scopes, targets, botTargets, owners, managers, availability, audienceName, connectionName } from "./extensionAccess";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { fetchJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";

const endpoint = "/api/v1/agent/profiles/extensions";
const setupEndpoint = "/api/v1/setup/extensions";

export function useExtensions(setup = false) {
  const identity = useOperatorIdentity();
  const url = setup ? setupEndpoint : endpoint;
  return useQuery({ queryKey: ["lead-extensions", operatorIdentityKey(identity), url],
    queryFn: () => fetchJSON(url, { account: identity.accountId }), staleTime: 0, retry: false });
}

function usePolicy(item = {}) {
  const [fields, setFields] = React.useState({});
  const credential = fields.credential_scope || item.credential_scope || "personal";
  const audience = fields.audience || item.audience || "all";
  const labels = fields.label_ids || item.label_ids || [];
  const invalid = (audience === "labels" && !labels.length) || (fields.limited && invalidToolNames(fields.tools));
  return { fields, setFields, credential, audience, labels, invalid, writes: (fields.write_mode || item.write_mode) === "approval" };
}

function ExtensionPolicy({ policy, scope, kind, options, initial, writesEnabled }) {
  const { credential, audience, labels, fields, setFields } = policy;
  if (scope === "personal") return null;
  function setAudience(value, ids = []) {
    const next = { ...fields, audience: value };
    delete next.label_ids;
    delete next.access_revision;
    if (value === "labels") Object.assign(next, { label_ids: ids, access_revision: options.access_revision });
    setFields(next);
  }
  return <>
    {scope === "account" && options && <>
      <label>Who can use it<Select className="mt-1 w-full" value={audience} onChange={(e) => setAudience(e.target.value)}>
        <option value="all">Everyone in this account</option>
        <option value="labels" disabled={!options.labels.length}>Selected access labels</option>
      </Select></label>
      {audience === "labels" && <fieldset className="grid gap-1">
        <legend>Choose at least one access label</legend>
        {options.labels.map(({ id, name }) => <label key={id} className="flex items-center gap-2">
          <Input type="checkbox" checked={labels.includes(id)} onChange={(e) => setAudience("labels",
            e.target.checked ? [...labels, id] : labels.filter((v) => v !== id))} />{name}
        </label>)}
        {!options.labels.length && <p>No labels remain. Nobody can use this capability.</p>}
      </fieldset>}
    </>}
    {kind === "mcp" && <>
      <div className="grid gap-2 rounded-lg bg-muted p-3">
        <label className="flex items-center gap-2 font-medium">
          <Input type="checkbox" checked={policy.writes} disabled={!writesEnabled && !policy.writes}
            onChange={(e) => setFields({ ...fields, write_mode: e.target.checked ? "approval" : "read" })} />
          Allow write tools with approval
        </label>
        <p className="text-muted-foreground">{writesEnabled
          ? "Each write waits for the person in the chat to approve the exact arguments. With a shared sign-in, that person can act as the shared provider account."
          : scope === "installation" ? "Enable connector.write in system.capabilities and require human approvals. The agent and approval store must allow writes."
          : "Ask a setup admin to check connector write access and approval permissions."}</p>
        {policy.writes && <p className="text-warning">Limit tools and access to the people who should be able to make these changes.</p>}
      </div>
      {initial && <>
        <label className="flex items-center gap-2">
          <Input type="checkbox" checked={!!fields.limited} onChange={(e) => setFields({ ...fields, limited: e.target.checked, tools: [] })} />
          Restrict tools before anyone connects
        </label>
        {fields.limited && <>
          <label>Allowed tool names<Textarea rows={2} placeholder="One exact MCP tool name per line"
            onChange={(e) => setFields({ ...fields, tools: [...new Set(e.target.value.split(/[\s,]+/).filter(Boolean))] })} /></label>
          {invalidToolNames(fields.tools) && <p role="alert">Enter up to 100 names using letters, numbers, dots, underscores or hyphens. Each name can have up to 100 characters.</p>}
          <p className="text-muted-foreground">An empty list blocks every tool. You can change permissions later.</p>
        </>}
      </>}
      <label>Who connects<Select className="mt-1 w-full" value={credential} onChange={(e) => setFields({ ...fields, credential_scope: e.target.value })}>
        {Object.entries(owners).filter(([key]) => key !== "installation" || scope === "installation")
          .map(([key, name]) => <option key={key} value={key}>{name}</option>)}
      </Select></label>
      <p className="text-muted-foreground">{credential === "personal" ? "Each user connects and chooses their own tools." :
        credential === "installation" ? "Eligible users across all accounts will use one provider identity and the tools the setup admin selects." :
        "An admin connects once per account. Everyone with access shares that provider account and its selected tools."}</p>
    </>}
  </>;
}

function AddExtension({ extensions, editable, send, pending, options, kinds, defaults, catalog, template, writesEnabled }) {
  const policy = usePolicy();
  const [pins, setPins] = React.useState([]);
  const [kind, setKind] = React.useState(template?.kind || "skill");
  const seed = template?.kind === kind ? template : {};
  const builtins = catalog.filter((entry) => entry.kind === "builtin");
  const [auth, setAuth] = React.useState("oauth");
  const [scope, setScope] = React.useState(template && editable.includes("account") ? "account" : editable[0]);
  const sharedOnly = kind === "mcp" && defaults?.personal_mode === "shared";
  const needsShared = sharedOnly && (scope === "personal" || policy.credential === "personal");
  const candidates = kind === "bot" ? extensions.filter((item) => item.kind !== "bot" && item.target === "selected" &&
    !item.blocked && !item.inactive && (scope === "personal" ? !item.restricted : item.scope !== "personal")) : [];
  // Admins can manage a label they do not hold. Every recipient must
  // already have access to the selected capability.
  const covers = (item) => scope !== "account" || item.audience !== "labels" ||
    (policy.audience === "labels" && policy.labels.length > 0 && policy.labels.every((id) => item.label_ids?.includes(id)));
  const invalidPins = pins.some((id) => !candidates.some((item) => item.id === id && covers(item)));
  return <form className="grid gap-3 rounded-xl border border-border p-4" onSubmit={(event) => {
    event.preventDefault();
    const fields = Object.fromEntries(new FormData(event.currentTarget));
    send({ action: "create", ...fields, ...policy.fields, ...(kind === "bot" && pins.length && { bot: { extension_ids: pins } }) });
  }}>
    <div className="grid gap-3 sm:grid-cols-2">
      <label>Type<Select className="mt-1 w-full" name="kind" value={kind} onChange={(e) => { setKind(e.target.value); setPins([]); policy.setFields({}); }}>
        {(kinds || [{ name: "skill", label: "Skill" }, { name: "mcp", label: "MCP connector" }]).map((entry) =>
          <option key={entry.name} value={entry.name}>{entry.label}</option>)}
      </Select></label>
      <label>Scope<Select className="mt-1 w-full" name="scope" value={scope} onChange={(e) => { setScope(e.target.value); setPins([]); policy.setFields({}); }}>
        {editable.map((key) => <option key={key} value={key}>{scopes[key]}</option>)}
      </Select></label>
    </div>
    <p className="text-muted-foreground">{scope === "personal" ? (kind === "mcp" && defaults?.personal_mode === "managed" ? "Only you can see this proposal until you recommend it." :
      kind === "builtin" ? "This rule applies only to your chats. You can recommend it to an account admin later." :
      sharedOnly ? "Personal connectors are disabled by setup." : "Only you can use this. You can recommend it to an account admin later.") :
      scope === "installation" ? "Setup admins manage this for all accounts. Account admins and users cannot override these settings." :
      "Account admins manage this for " + (options?.name || "this account") + ". Users cannot override these settings."}</p>
    {kind === "builtin" ? <>
      <label>Built-in tool<Select className="mt-1 w-full" name="name" defaultValue={seed.name}>
        {builtins.map((item) => <option key={item.name} value={item.name}>{capabilityTitle(item)}</option>)}
      </Select></label>
      <p>These tools are normally available on eligible bots. Adding a rule limits the tool to the audience and bots you select. Removing the rule restores inherited access.</p>
    </> : <label>Capability name<Input key={kind} name="name" defaultValue={seed.name} required maxLength={64} /></label>}
    <label>{kind === "bot" ? "Distribution" : "Where it runs"}<Select className="mt-1 w-full" name="target" defaultValue={seed.target || (kind === "bot" ? "default" : kind === "mcp" ? "selected" : "all")} key={kind}>
      {Object.entries(kind === "bot" ? botTargets : targets).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
    </Select></label>
    <ExtensionPolicy writesEnabled={writesEnabled} initial policy={policy} scope={scope} kind={kind} options={options} />
    {kind === "bot" ? <>
      <p>People choose this specialist for a chat. Their primary bot stays fixed. Required bots cannot be removed from the picker.</p>
      <label>Description<Input name="description" defaultValue={seed.description} maxLength={300} /></label>
      {candidates.map((item) => (
        <label key={item.id} className="flex items-center gap-2">
          <Input type="checkbox" checked={pins.includes(item.id)} disabled={!pins.includes(item.id) && (pins.length >= 8 || !covers(item))}
            onChange={(e) => setPins(e.target.checked ? [...pins, item.id] : pins.filter((id) => id !== item.id))} />
          Include {capabilityTitle(item)} · {kindName(item)}{!covers(item) && " · Choose a matching audience first"}
        </label>
      ))}
      {invalidPins && <p role="alert">Remove unavailable selections or narrow the audience before saving.</p>}
      <label>Bot instructions<Textarea name="content" defaultValue={seed.content} required rows={5} maxLength={2048} /></label>
    </> : kind === "knowledge" ? <KnowledgeInput /> : kind === "instruction" ? <>
      <p>These instructions apply on every matching turn, within the bot’s existing permissions.</p>
      <label>Standing instructions<Textarea name="content" defaultValue={seed.content} required rows={5} maxLength={8192} /></label>
    </> : kind === "builtin" ? null : kind === "skill" ? <>
      <label>When to use it<Input name="description" defaultValue={seed.description} required maxLength={200} /></label>
      <label>Instructions<Textarea name="content" defaultValue={seed.content} required rows={4} maxLength={8192} /></label>
    </> : <>
      <label>MCP server URL<Input name="url" defaultValue={seed.url} required type="url" placeholder="https://example.com/mcp" /></label>
      <label>Sign-in method<Select className="mt-1 w-full" name="auth" value={auth} onChange={(e) => setAuth(e.target.value)}>
        <option value="oauth">OAuth</option><option value="bearer">Bearer token</option><option value="none">Public server</option>
      </Select></label>
      {auth === "oauth" && <>
        <label>Public client ID<Input name="client_id" placeholder="Leave blank for dynamic registration" /></label>
        <label>OAuth scopes<Input name="scopes" placeholder="Optional, separated by spaces" /></label>
        <p className="break-all text-muted-foreground">Use {window.location.origin}{policy.credential === "installation" ? "/admin/setup" : "/user/bots"} as the redirect URI.</p>
      </>}
      <p className="text-muted-foreground">Use a trusted public HTTPS server. Keep credentials out of the URL.</p>
    </>}
    {needsShared ? <p className="text-warning">Setup requires an admin connection. {editable.length > 1 || scope === "installation" ? "Choose an admin scope and admin sign-in." : "Ask an account admin to add the server."}</p>
      : kind === "mcp" && scope === "personal" && defaults?.personal_mode === "managed" ? <p>Save this proposal and recommend it to your account admin. You can connect after approval.</p>
      : kind === "mcp" && <p>After adding the connector, {policy.credential === "personal" ? "each user" : policy.credential === "account" ? "an account admin" : "a setup admin"} must connect and select tools in {policy.credential === "installation" ? "Setup" : "Bots"}.</p>}
    <Button type="submit" disabled={pending || policy.invalid || needsShared || invalidPins}>Add {kind === "mcp" ? "connector" : kindName({ kind }).toLowerCase()}</Button>
  </form>;
}

function Disconnect({ item, act }) {
  const [confirming, setConfirming] = React.useState(false);
  if (confirming) return <div className="flex flex-wrap items-center gap-2">
    <p>Disconnect {item.name} for {item.credential_scope === "installation" ? "all accounts" : "everyone using it in this account"}?</p>
    <Button size="sm" variant="destructive" onClick={() => act("disconnect")}>Confirm disconnect</Button>
    <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>Cancel</Button>
  </div>;
  return <Button size="sm" variant="outline" onClick={() => item.credential_scope ? setConfirming(true) : act("disconnect")}>Disconnect</Button>;
}

export function beginConnectorSignIn(reply, input, accountId, setup, chat) {
  sessionStorage.setItem("mcp-" + reply.state, JSON.stringify({ setup, accountId, id: input.id, version: input.version, revision: input.revision, continuation: reply.continuation, chat }));
  window.location.assign(reply.authorize);
}

export function postExtension(body, account, setup = false) {
  return fetchJSON(setup ? setupEndpoint : endpoint, {
    account, method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
  });
}

export function Connect({ item, act, chat = false }) {
  const [tools, setTools] = React.useState(item.tools || []);
  const [replace, setReplace] = React.useState(false);
  const expired = ["sign_in", "tools_changed"].includes(item.health?.status);
  if (!item.revision || replace) return <form className="flex flex-wrap gap-2" onSubmit={(e) => {
    e.preventDefault();
    e.stopPropagation();
    const form = e.currentTarget;
    act(item.auth === "oauth" ? "authorize" : "connect", Object.fromEntries(new FormData(form)));
    form.reset();
  }}>
    {replace && <p className="w-full">Reconnecting replaces this sign-in. You’ll need to select tools again.</p>}
    {item.auth === "bearer" && <Input required autoComplete="off" name="token" aria-label="Bearer token" type="password" placeholder="Your bearer token" />}
    <Button size="sm" type="submit">{item.auth === "oauth" ? "Sign in with OAuth" : "Connect"}</Button>
    {replace && <Button type="button" variant="ghost" size="sm" onClick={() => setReplace(false)}>Cancel</Button>}
  </form>;
  return <div className="grid gap-2">
    <Health item={item} act={act} />
    {(expired || (chat && item.connected)) && <Button size="sm" type="button" variant="secondary" onClick={() => setReplace(true)}>Reconnect</Button>}
    {!expired && <>
      <p>Choose up to eight tools. Read tools send arguments to the server and return results to the model. {item.write_mode === "approval" && "Write tools require approval every time. Test chats cannot send writes."}</p>
      <div className="grid max-h-44 gap-2 overflow-auto">
        {item.available?.map((name) => <label key={name} className="flex items-center gap-2 break-all">
          <Input type="checkbox" checked={tools.includes(name)} disabled={item.blocked_tools?.includes(name) || (tools.length >= 8 && !tools.includes(name))}
            onChange={() => setTools(tools.includes(name) ? tools.filter((t) => t !== name) : [...tools, name])} />{name}{item.write_tools?.includes(name) && <span className="text-xs text-warning">Write · approval required</span>}{item.blocked_tools?.includes(name) && <span className="ml-auto text-xs text-muted-foreground">Blocked by admin</span>}
        </label>)}
      </div>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" disabled={JSON.stringify(tools) === JSON.stringify(item.tools || [])} onClick={() => act("select", { tools })}>Save tools</Button>
      </div>
    </>}
    {!chat && <Disconnect item={item} act={act} />}
  </div>;
}

function ExtensionRow({ extensions, item, send, editable, review, setup, account, options, expanded, toggle, defaults, writesEnabled }) {
  const policy = usePolicy(item);
  const [removing, setRemoving] = React.useState(false);
  const [target, setTarget] = React.useState(item.target);
  const changed = policy.writes !== (item.write_mode === "approval") || policy.credential !== (item.credential_scope || "personal") || policy.audience !== (item.audience || "all") ||
    (policy.audience === "labels" && (policy.labels.length !== (item.label_ids || []).length || policy.labels.some((id) => !item.label_ids?.includes(id))));
  const dirty = changed || target !== item.target;
  const act = (action, fields = {}) => send({ action, id: item.id, version: item.version, revision: item.revision, ...fields });
  const mcp = item.kind === "mcp";
  const bot = item.kind === "bot";
  const destinations = bot ? botTargets : targets;
  const Icon = mcp ? Plug : BookOpenText;
  const manager = editable.includes(item.scope) && (setup || item.scope !== "installation");
  const personal = item.scope === "personal";
  const waiting = item.status === "recommended";
  const canConnect = mcp && !item.connection_locked && (!setup || item.credential_scope === "installation");
  const [state, tone] = availability(item, setup);
  const detailsId = React.useId();
  const open = review || expanded;
  const owner = owners[item.credential_scope || "personal"];
  const needsShared = mcp && defaults?.personal_mode === "shared" && policy.credential === "personal";
  const facts = [
    ["Managed by", managers[item.scope]],
    ["Access", item.profile_backed && !personal ? "Published audience" : audienceName(item, options)],
    [bot ? "Distribution" : "Bots", destinations[item.target]],
    ...(mcp && item.write_mode === "approval" ? [["Writes", !writesEnabled ? "Unavailable with current permissions" : item.write_count ? "The chat owner must approve each write" : "Allowed with approval once selected"]] : []),
    ...(mcp ? [["Connection", setup && !item.credential_scope ? "Each user connects in Bots" : connectionName(item)]] : []),
  ];
  return <article className="grid min-w-0 gap-3 rounded-xl border border-border p-4" aria-label={capabilityTitle(item)}>
    <header className="flex flex-wrap items-center gap-2.5">
      <span className="rounded-lg bg-muted p-2 text-brand"><Icon size={18} aria-hidden /></span>
      <div className="min-w-0 flex-1">
        <h3 className="break-words text-base font-semibold leading-5">{capabilityTitle(item)}</h3>
        <p className="text-xs text-muted-foreground">{kindName(item)} · {review ? "Recommended by member " + item.author : scopes[item.scope]}</p>
      </div>
      {review ? <Badge variant="info">For review</Badge> : <Badge variant={tone}>{state}</Badge>}
    </header>
    {review ? <p>Requested for <strong>{destinations[item.target]}</strong></p> :
      <dl className="grid gap-1">
        {facts.map(([key, value]) => <div key={key} className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-2">
          <dt className="text-muted-foreground">{key}</dt>
          <dd className="break-words">{value}</dd>
        </div>)}
      </dl>}
    {!review && <>
      {item.blocked && <p className="text-warning">{restrictions[item.blocked]}</p>}
      {item.tools_blocked && <p className="text-warning">{restrictions.tools_blocked}</p>}
      {item.inactive && <p>{managers[item.inactive]} settings take priority for this name{mcp && " or server"}. This copy is inactive.</p>}
      {item.restricted && <p>You can manage this capability. Your access label does not allow using it.</p>}
      {personal && waiting && <p className="text-warning">Awaiting account approval. An admin will decide whether to share it.</p>}
      {personal && item.status === "declined" && <p>The account admin declined this recommendation. It stays personal.</p>}
      {mcp && !item.blocked && !item.tools_blocked && !(setup && !item.credential_scope) && !item.inactive && item.connection_locked && !item.restricted &&
        <p className="text-muted-foreground">{owner} connects in {item.credential_scope === "installation" ? "Setup" : "Bots"}.
          {!setup && (item.connected ? " The admin chooses the tools." : " Awaiting connection or tool selection.")}</p>}
      <div className="flex flex-wrap items-center justify-between gap-2">
        {bot && !setup && !item.inactive && !item.blocked && !item.restricted && item.target !== "required" &&
          <Button size="sm" variant="outline" onClick={() => act(item.assigned ? "unassign" : "assign")}>{item.assigned ? "Remove from my bots" : "Add to my bots"}</Button>}
        {!manager && <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground"><Lock size={13} aria-hidden />{scopes[item.scope]} settings locked</span>}
        <Button variant={canConnect && !item.connected && !item.inactive && !item.blocked ? "secondary" : "outline"} size="sm" className="ml-auto"
          aria-expanded={open} aria-controls={detailsId} onClick={() => {
            setRemoving(false);
            policy.setFields({});
            setTarget(item.target);
            toggle();
          }}>
          {open ? "Close details" : canConnect && !item.inactive && !item.blocked ? item.revision ? "Tools and settings" : "Set up connection" : manager || item.can_govern ? "Manage" : "View details"}
          {open ? <ChevronUp aria-hidden /> : <ChevronDown aria-hidden />}
        </Button>
      </div>
    </>}
    {open && <div id={detailsId} className="grid min-w-0 gap-3 border-t border-border pt-3">
      {mcp ? <div className="grid gap-1 break-all">
        <p className="font-medium">{item.url}</p>
        <p className="text-muted-foreground">{item.auth === "oauth" ? "OAuth · Client ID " + (item.client_id || "(dynamic)") + " · Scopes " + (item.scopes || "(server defaults)") :
          item.auth === "bearer" ? "Bearer token" : "Public server"}</p>
      </div> : <>
        <p className="break-words">{item.description}</p>
        {item.content && <p className="max-h-60 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-muted p-3">{item.content}</p>}
        {item.bot?.extension_ids?.map((id) => {
          const pin = extensions.find((entry) => entry.id === id);
          return <p key={id}>Includes {pin ? capabilityTitle(pin) : "an unavailable capability"}</p>;
        })}
        {item.kind === "builtin" && <p>This rule restricts a built-in tool. Removing the rule restores inherited access.</p>}
      </>}
      {!item.inactive && item.target === "selected" && <p className="text-muted-foreground">Select this in the editor for each custom bot that needs it.</p>}
      {review ? <>
        <h4 className="font-semibold">Access after approval</h4>
        <ExtensionPolicy writesEnabled={writesEnabled} initial policy={policy} scope="account" kind={item.kind} options={options} />
        <p className="rounded-lg bg-muted p-3">Account admins will manage this capability.
          {mcp && " Approval disconnects the original user. Their credentials won’t be shared."}</p>
        <div className="flex flex-wrap gap-2">
          {needsShared && <p>Setup requires an account admin to connect.</p>}
          <Button size="sm" disabled={policy.invalid || needsShared} onClick={() => act("publish", policy.fields)}>Approve for account</Button>
          <Button size="sm" variant="outline" onClick={() => act("decline")}>Decline</Button>
        </div>
      </> : <>
        {!dirty && <CapabilityControls {...{ item, setup, act }} />}
        {canConnect && !dirty && ((!item.inactive && !item.blocked) || item.revision) && <section className="grid min-w-0 gap-2">
          <h4 className="font-semibold">{item.credential_scope ? owner + " connection" : "Your connection"}</h4>
          {item.credential_scope && <p className="text-warning">{item.credential_scope === "installation" ? "Everyone across all accounts" : audienceName(item, options)} can use the selected tools with this provider account. Disconnecting stops access for everyone who shares it.</p>}
          {item.inactive || item.blocked ? <Disconnect item={item} act={act} /> : <Connect item={item} act={act} />}
        </section>}
        {item.profile_backed && <p>Use the bot’s details in Bots to edit its definition, recommend it or review its audience.</p>}
        {manager && !item.inactive && !waiting && !(item.profile_backed && personal) && <section className="grid gap-3 border-t border-border pt-3">
          <h4 className="font-semibold">{scopes[item.scope]} settings</h4>
          <label>{bot ? "Distribution" : "Where it runs"}<Select aria-label={"Target for " + capabilityTitle(item)} className="mt-1 w-full" value={target} onChange={(event) => setTarget(event.target.value)}>
            {Object.entries(destinations).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          </Select></label>
          {!item.profile_backed && <ExtensionPolicy writesEnabled={writesEnabled} policy={policy} scope={item.scope} kind={item.kind} options={options} />}
          {dirty && <>
            {needsShared && <p>Setup requires an admin connection.</p>}
            {mcp && <p className="text-warning">{personal ? "Saving disconnects your tools." : "Saving disconnects all members."} Connect again and select tools to restore access.</p>}
            <div className="flex flex-wrap gap-2">
              <Button size="sm" disabled={policy.invalid || needsShared} onClick={() => act("retarget", { target, rule_version: item.rule?.version, ...policy.fields })}>{changed ? "Save settings" : "Save target"}</Button>
              <Button size="sm" variant="ghost" onClick={() => { setTarget(item.target); policy.setFields({}); }}>Cancel changes</Button>
            </div>
          </>}
        </section>}
        {personal && account && !dirty && (!item.inactive || waiting) && <div className="grid justify-items-start gap-2 border-t border-border pt-3">
          <p>{item.profile_backed ? "An account admin reviews this bot and chooses its audience." : "Approval transfers this capability to account admins."} {mcp && "Your credentials stay private and your connection will be cleared."}</p>
          {waiting ? <Button variant="outline" size="sm" onClick={() => act("withdraw")}>Withdraw recommendation</Button> :
            <Button variant="outline" size="sm" onClick={() => act("recommend")}>{item.status === "declined" ? "Recommend again" : "Recommend for account"}</Button>}
        </div>}
        {!item.profile_backed && manager && !dirty && <div className="flex flex-wrap items-center gap-2 border-t border-border pt-2">
          {removing ? <>
            <p>Remove {capabilityTitle(item)} {personal ? "from your bots and chats" : item.scope === "account" ? "for this account" : "for all accounts"}?</p>
            <Button variant="destructive" size="sm" onClick={() => act("delete")}>Confirm removal</Button>
            <Button variant="ghost" size="sm" onClick={() => setRemoving(false)}>Cancel</Button>
          </> : <Button variant="ghost" className="text-destructive" size="sm" onClick={() => setRemoving(true)}>Remove</Button>}
        </div>}
      </>}
    </div>}
  </article>;
}

export default function LeadExtensions({ setup = false, bots = [], skills = [], onReviewBot }) {
  const query = useExtensions(setup);
  const navigate = useNavigate();
  const { search } = useLocation();
  const handledState = React.useRef("");
  const [returning, setReturning] = React.useState(false);
  const identity = useOperatorIdentity();
  const accountId = setup ? "" : identity.accountId;
  const client = useQueryClient();
  const [page, setPage] = React.useState("library");
  const [template, setTemplate] = React.useState(null);
  const initialConnector = new URLSearchParams(search).get("connector") || "";
  const [expanded, setExpanded] = React.useState(initialConnector);
  const [filter, setFilter] = React.useState("");
  const [recent, setRecent] = React.useState(initialConnector);
  const top = React.useRef(null);
  const [notice, setNotice] = React.useState("");
  const change = useMutation({
    mutationFn: (body) => postExtension(body, accountId, setup),
    onError: (error) => {
      top.current?.scrollIntoView?.({ block: "start" });
      if (error.status === 409 || error.status === 404) client.invalidateQueries({ queryKey: ["lead-extensions"] });
    },
    onSettled: (_data, _error, input) => {
      // The mutation cache retains variables after completion.
      delete input.token;
      delete input.code;
      delete input.continuation;
    },
    onSuccess: async (reply, input) => {
      if (input.action === "authorize") {
        beginConnectorSignIn(reply, input, accountId, setup);
        return;
      }
      const notices = {
        personal_policy: "Server policy saved.", suspend: "Suspended. Saved settings are unchanged.", resume: "Suspension removed.",
        tool_policy: "Tool permissions saved.", revoke: "Connection revoked.", revoke_all: "Connections revoked.",
        check: healthLabels[reply?.status], create: "Saved.", recommend: "Sent for account review. You can withdraw it until an admin decides.",
        withdraw: "Recommendation withdrawn. This stays personal.", publish: "Approved. Account admins now manage this capability.",
        decline: "Declined. The original stays personal.", disconnect: "Disconnected.", select: "Tool selection saved.",
        assign: "Added to your bots.", unassign: "Removed from your bots.", delete: "Removed.", retarget: "Settings saved.",
      };
      setNotice(["exchange", "connect"].includes(input.action) ? "Connected. Choose the tools to allow below." : notices[input.action]);
      if (["create", "publish", "exchange", "connect"].includes(input.action)) {
        setPage("library");
        setFilter("");
        setRecent(input.id || reply?.id || "");
        setExpanded(input.id || reply?.id || "");
      }
      await Promise.all(["lead-extensions", "bot-directory", "agent-profiles", "bot-publication"].map((key) => client.invalidateQueries({ queryKey: [key] })));
      top.current?.scrollIntoView?.({ block: "start" });
    },
  });
  React.useEffect(() => {
    const params = new URLSearchParams(search);
    const state = params.get("state");
    if (!state || handledState.current === state || (!params.has("code") && !params.has("error"))) return;
    handledState.current = state;
    navigate(setup ? "/admin/setup" : "/user/bots", { replace: true });
    const key = "mcp-" + state;
    let pending;
    try {
      const raw = sessionStorage.getItem(key);
      sessionStorage.removeItem(key);
      pending = JSON.parse(raw);
    } catch {
      // Storage can be unavailable after the redirect.
    }
    if (!pending?.continuation || !pending.id || !pending.version) {
      setNotice("Sign-in expired. Start again in this tab.");
      return;
    }
    const chat = pending.chat;
    if (!!pending.setup !== setup || pending.accountId !== accountId || (chat && (setup || chat.identity !== operatorIdentityKey(identity)))) {
      setNotice("Sign-in cancelled or account changed. Try again.");
      return;
    }
    const back = (failed) => {
      const query = new URLSearchParams(chat.thread ? { thread: chat.thread } : { bot: chat.bot || "" });
      navigate("/user/agent?" + query, { replace: true, state: {
        connectorReturn: { ...chat, id: pending.id, version: pending.version, failed },
      } });
    };
    if (params.has("error") || !params.get("code")) {
      if (chat) return back(true);
      setNotice("Sign-in cancelled or account changed. Try again.");
      return;
    }
    if (chat) setReturning(true);
    change.mutate({ action: "exchange", id: pending.id, version: pending.version, revision: pending.revision, continuation: pending.continuation,
      code: params.get("code"), state, issuer: params.get("iss") || "" }, chat ? { onSettled: (_, error) => back(!!error) } : {});
  }, [setup, accountId, search, navigate]);
  if (returning) return <p role="status">Finishing sign-in and returning to chat…</p>;
  if (query.error) return <p role="alert">{query.error.message}</p>;
  if (!query.data) return <p>Loading capabilities…</p>;
  const { editable, extensions, reviews = [], label_options: options, defaults, kinds, catalog = [], writes_enabled: writesEnabled } = query.data;
  const send = (input) => { setNotice(""); change.mutate(input); };
  const hasCatalog = catalog.length > 0 || query.data.blueprints?.length || query.data.revenue_operations ||
    query.data.standing_blueprints?.length || query.data.blueprint_protocols || query.data.blueprint_actions || query.data.blueprint_library;
  const pages = { library: "Library (" + extensions.length + ")", ...(hasCatalog && { catalog: "Catalog" }), connections: "Connections", activity: "Activity", ...(editable.includes("account") && { review: "Review (" + reviews.length + ")" }), add: "Add" };
  const row = (item, review) => <ExtensionRow extensions={extensions} key={[item.id, item.version, item.revision, item.blocked, item.blocked_tools, item.tools, item.rule?.version, item.inherited?.version, defaults?.version, options?.access_revision].join("/")}
    writesEnabled={writesEnabled} defaults={defaults} options={options} item={item} send={send} review={review} expanded={expanded === item.id}
    toggle={() => { setExpanded(expanded === item.id ? "" : item.id); setNotice(""); change.reset(); }}
    setup={setup} editable={editable} account={accountId} />;
  const listed = extensions.filter((item) => page !== "connections" || item.kind === "mcp").filter((item) => [capabilityTitle(item), item.name, kindName(item), item.kind, item.scope, (item.kind === "bot" ? botTargets : targets)[item.target], item.url, availability(item, setup)[0]]
    .some((value) => value?.toLowerCase().includes(filter.trim().toLowerCase())));
  const recentIndex = recent ? listed.findIndex((item) => item.id === recent) : -1;
  if (recentIndex > 0) listed.unshift(...listed.splice(recentIndex, 1));
  return <fieldset ref={top} disabled={change.isPending} className="grid min-w-0 scroll-mt-24 gap-4 pb-6 text-sm">
    {!setup && <p className="text-muted-foreground">{editable.includes("account")
      ? "Manage your personal capabilities and this account’s rules. You can narrow setup permissions for this account."
      : "Manage your personal capabilities and connections. Admins control shared settings."}</p>}
    <div role="group" aria-label="Capabilities" className="flex flex-wrap items-center gap-1">
      {Object.entries(pages).map(([id, title]) => <Button key={id} size="sm" aria-pressed={page === id}
        variant={id === "add" ? "default" : page === id ? "secondary" : "ghost"} className={id === "add" ? "ml-auto" : ""}
        onClick={() => { setPage(id); setTemplate(null); setFilter(""); setRecent(""); setExpanded(""); setNotice(""); change.reset(); }}>
        {id === "add" && <Plus aria-hidden />}{title}
      </Button>)}
    </div>
    {change.isPending && <p role="status">Saving…</p>}
    {change.error && <p role="alert" className="rounded-lg bg-muted p-3 text-destructive">{change.error.message}</p>}
    {notice && <p role="status" className="rounded-lg bg-muted p-3">{notice}</p>}
    {page === "activity" && <CapabilityActivity setup={setup} admin={editable.includes("account")} items={extensions} bots={bots} />}
    {(page === "connections" || page === "add" && !setup) && <ServerPolicy key={defaults?.version} defaults={defaults} setup={setup} send={send} />}
    {page === "catalog" && <CapabilityCatalog catalog={catalog} installed={extensions} defaults={defaults} editable={editable}
      workflows={query.data.standing_blueprints} revenue={query.data.revenue_operations} blueprints={query.data.blueprints}
      privateLibrary={query.data.blueprint_library} actions={query.data.blueprint_actions} protocols={query.data.blueprint_protocols} bots={bots} skills={skills}
      choose={(item) => { setTemplate(item); setPage("add"); top.current?.scrollIntoView?.({ block: "start" }); }} />}
    {page === "add" && <AddExtension extensions={extensions} writesEnabled={writesEnabled} template={template} catalog={catalog} kinds={kinds} defaults={defaults} key={options?.access_revision} options={options} editable={editable} pending={change.isPending} send={send} />}
    {page === "review" && <>
      <p className="text-muted-foreground">{reviews.length ? "Check the instructions or server, then choose who can use it in " + (options?.name || "this account") + "." : "No recommendations are waiting for review."}</p>
      {reviews.map((item) => item.profile_backed ? (
        <article className="grid gap-2 rounded-xl border border-border p-4" key={item.id}>
          <h3 className="font-semibold">{item.name}</h3>
          <p>Bot · Revision {item.version}</p>
          <p>{item.description}</p>
          <Button disabled={!onReviewBot} onClick={() => onReviewBot(item)}>Review bot and audience</Button>
        </article>
      ) : row(item, true))}
    </>}
    {(page === "library" || page === "connections") && <>
      {page === "connections" && !extensions.some((item) => item.kind === "mcp") ? <p>No connectors yet. Choose Add to get started.</p> : !extensions.length ? <p>No capabilities yet. Choose Add to get started.</p> : <>
        <details className="text-muted-foreground">
          <summary className="cursor-pointer">How do inherited settings work?</summary>
          <p className="mt-2">Setup admins set the rules across accounts. Account admins can add more for their account. You can add your own. A matching name within a type or a matching server address keeps the higher level’s settings, even on bots where it’s unavailable.</p>
          <p className="mt-2">New chats start with your primary bot. Adding a specialist makes it available to choose for a conversation.</p>
        </details>
        {(extensions.length > 5 || filter) && <SearchField aria-label="Find a capability" placeholder="Search by name, type or scope" value={filter} onChange={(e) => setFilter(e.target.value)} />}
        {!listed.length && <p>No matching capabilities.</p>}
        {listed.map((item) => row(item, false))}
      </>}
    </>}
  </fieldset>;
}
