import React from "react";
import { Textarea } from "@/components/ui/textarea";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";

import { accessPatch } from "@/app/accessPolicy";
import { fetchJSON } from "@/services/graphql";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import AccessGrants from "./AccessGrants";
import AccessPlanner from "./AccessPlanner";
import AccountLink from "./AccountLink";
import AccountInvites from "./AccountInvites";
import SourceAccessLookup from "./SourceAccessLookup";
import StandingAccessReview from "./StandingAccessReview";

const makeID = (name) => name.trim().toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_+|_+$/g, "");
const validID = /^[a-z][a-z0-9_]{0,47}$/;
const roleName = (role) => role === "@identity" ? "Verified identity roles" : role;

function SourceMode({ source, sources, onChange, scope }) {
  const value = sources?.[source.name] === true ? "write" : Object.hasOwn(sources || {}, source.name) ? "read" : "none";
  return <label className="grid grid-cols-2 items-center gap-2 text-sm">
    {source.name}{source.retired ? " (removed)" : ""}
    <Select aria-label={scope + " for " + source.name} value={value} onChange={(event) => {
      const next = { ...sources, [source.name]: event.target.value === "write" };
      if (event.target.value === "none") delete next[source.name];
      onChange(next);
    }}>
      <option value="none">No access</option>
      <option value="read" disabled={source.retired}>Read</option>
      {(!source.read_only && !source.retired || value === "write") && <option value="write" disabled={source.read_only || source.retired}>Read and write</option>}
    </Select>
  </label>;
}

function mergeRosterPolicy(policy, page) {
  const teamPage = new Map((page.teams || []).map((team) => [team.id, team]));
  const labels = new Set((policy.labels || []).map((label) => label.id));
  const assignments = Object.fromEntries(Object.entries(page.assignments || {}).filter(([, id]) => labels.has(id)));
  return {
    ...policy,
    assignments: { ...policy.assignments, ...assignments },
    teams: (policy.teams || []).map((team) => team.archived ? team : ({
      ...team, members: { ...team.members, ...teamPage.get(team.id)?.members },
    })),
  };
}

function AuditEvent({ url, event }) {
  const [open, setOpen] = React.useState(false);
  const [cursor, setCursor] = React.useState("");
  const detail = useQuery({
    queryKey: ["access-audit-changes", url, event.id, cursor],
    queryFn: () => fetchJSON(url + "?history_event=" + encodeURIComponent(event.id)
      + (cursor ? "&after_change=" + encodeURIComponent(cursor) : "")),
    enabled: open && event.change_count > 0,
  });
  return <details className="rounded-md border p-2 text-sm" onToggle={(change) => setOpen(change.currentTarget.open)}>
    <summary>{event.action.replaceAll("_", " ")} · {new Date(event.created_at).toLocaleString()}</summary>
    <p>{event.user_id ? "User " + event.user_id : "DeepORG"}</p>
    {event.comment && <p className="whitespace-pre-wrap break-words">{event.comment}</p>}
    {detail.isLoading && <p role="status">Loading changes…</p>}
    {detail.error && <p role="alert">{detail.error.message}</p>}
    <ul className="mt-1 space-y-2">
      {(detail.data?.changes || []).map((change, index) => <li key={index}>
        <strong>{change.resource.replaceAll("_", " ")} {change.key}</strong>
        {change.before && <pre className="overflow-auto whitespace-pre-wrap text-xs">Before {JSON.stringify(change.before, null, 2)}</pre>}
        {change.after && <pre className="overflow-auto whitespace-pre-wrap text-xs">After {JSON.stringify(change.after, null, 2)}</pre>}
      </li>)}
    </ul>
    {detail.data?.next_after_change && <Button size="sm" variant="ghost"
      onClick={() => setCursor(detail.data.next_after_change)}>More changes</Button>}
    {cursor && <Button size="sm" variant="ghost" onClick={() => setCursor("")}>First changes</Button>}
  </details>;
}

export default function AccountAccess({ account, canAsk }) {
  const client = useQueryClient();
  const url = "/api/v1/accounts/" + account + "/account-access";
  const queryKey = ["account-access", account];
  const personPanels = React.useRef(new Map());
  const { data, error, isLoading } = useQuery({ queryKey, queryFn: () => fetchJSON(url), retry: false });
  const people = React.useRef(null);
  const [draft, setDraft] = React.useState();
  const [baseline, setBaseline] = React.useState();
  const [comment, setComment] = React.useState("");
  const [membershipEdits, setMembershipEdits] = React.useState({});
  const [newUser, setNewUser] = React.useState("");
  const [history, setHistory] = React.useState();
  const historyQuery = useQuery({
    queryKey: ["account-access-history", account, history],
    queryFn: () => fetchJSON(url + "?history=1" + (history ? "&before=" + encodeURIComponent(history) : "")),
    enabled: history != null,
  });
  const [label, setLabel] = React.useState("");
  const [team, setTeam] = React.useState("");
  const [name, setName] = React.useState("");
  const [saved, setSaved] = React.useState(false);
  const policy = draft || data?.policy;
  const review = useMutation({
    mutationFn: (body) => fetchJSON(url + "/preview", {
      method: "POST", headers: { "Content-Type": "application/json" }, body,
    }),
  });
  const save = useMutation({
    mutationFn: (next) => fetchJSON(url, {
      method: "PATCH", headers: { "Content-Type": "application/json" }, body: JSON.stringify(next),
    }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey });
      void client.invalidateQueries({ queryKey: ["account-access-history", account] });
      setBaseline(undefined);
      setMembershipEdits({});
      setComment("");
      client.invalidateQueries({ queryKey: ["console-bootstrap"] });
      setDraft(undefined);
      setSaved(true);
      review.reset();
    },
    onError: (error) => {
      if (error.status === 409) review.reset();
    },
  });

  const loadMore = useMutation({
    mutationFn: async () => {
      const page = await fetchJSON(url + "?after_user=" + encodeURIComponent(data.next_after_user));
      if (page.policy.version !== data.policy.version) {
        throw new Error("Account access changed while loading members. Refresh before editing the next page.");
      }
      return page;
    },
    onSuccess: (page) => {
      client.setQueryData(queryKey, (current) => ({
        ...current, members: [...current.members, ...page.members], next_after_user: page.next_after_user,
        policy: mergeRosterPolicy(current.policy, page.policy),
      }));
      setBaseline((current) => current && mergeRosterPolicy(current, page.policy));
      setDraft((current) => current && mergeRosterPolicy(current, page.policy));
    },
  });

  if (isLoading) return <p role="status" className="text-sm">Loading account access…</p>;
  if (error || !policy) return <p role="alert" className="text-sm">{error?.message || "Account access is unavailable."}</p>;

  const labels = policy.labels || [];
  const teams = (policy.teams || []).filter((item) => !item.archived);
  const selectedLabel = labels.find((item) => item.id === label);
  const selectedTeam = teams.find((item) => item.id === team);
  const newID = makeID(name);
  const ceiling = policy.source_ceiling || {};
  const labelRoles = (data.roles || []).filter((role) => policy.label_roles?.includes(role));
  const labelSources = (data.sources || []).filter((source) => Object.hasOwn(ceiling, source.name));

  function edit(value) {
    if (!baseline) setBaseline(data.policy);
    setDraft({ ...policy, ...value });
    setSaved(false);
  }
  function changeLabel(value) {
    edit({ labels: labels.map((item) => item.id === label ? { ...item, ...value } : item) });
  }
  function changeTeam(value) {
    edit({ teams: (policy.teams || []).map((item) => item.id === team ? { ...item, ...value } : item) });
  }
  function assignProfile(member, profile) {
    const assignments = { ...policy.assignments };
    if (profile) assignments[member.membership_id] = profile;
    else delete assignments[member.membership_id];
    edit({ assignments });
  }

  function changeTeamRights(teamID, memberID, rights) {
    edit({ teams: (policy.teams || []).map((item) => {
      if (item.id !== teamID) return item;
      const members = { ...item.members };
      if (rights) members[memberID] = rights;
      else delete members[memberID];
      return { ...item, members };
    }) });
  }

  function add(kind) {
    if (kind === "label") {
      edit({ labels: [...labels, { id: newID, name: name.trim(), role: labelRoles[0], sources: {} }] });
      setLabel(newID);
    } else {
      edit({ teams: [...(policy.teams || []), { id: newID, name: name.trim(), subjects: [], members: {} }] });
      setTeam(newID);
    }
    setName("");
  }

  function stageMember(user, choice) {
    if (!baseline) setBaseline(data.policy);
    setMembershipEdits((previous) => ({ ...previous, [user]: choice }));
    setSaved(false);
  }

  const hasEdits = Boolean(draft || Object.keys(membershipEdits).length);
  const batch = hasEdits && accessPatch(baseline, {
    ...policy, teams: (policy.teams || []).map((item) => item.subjects ? {
      ...item, subjects: item.subjects.map((topic) => topic.trim()).filter(Boolean),
    } : item),
  }, comment, Object.entries(membershipEdits).map(([user_id, fields]) => ({ user_id, ...fields })));
  const payload = hasEdits ? JSON.stringify(batch) : "";
  const reviewed = payload && payload === review.variables ? review.data : null;
  const roster = data.members || [];
  const existingUsers = new Set(roster.map((member) => member.user_id));

  return <fieldset disabled={save.isPending || review.isPending} className="grid gap-4 border-t pt-4">
    <legend className="text-sm font-semibold">Account access and teams</legend>
    {canAsk && !hasEdits && <AccessPlanner key={account} account={account} admin />}
    <AccountInvites account={account} labels={data.policy.labels || []} teams={data.policy.teams || []} />
    <AccessGrants manage key={"grants-" + data.policy.version} url={url + "/grants"} members={roster} teams={data.policy.teams || []}
      sources={(data.sources || []).filter((s) => !s.retired && Object.hasOwn(data.policy.source_ceiling || {}, s.name))}
      roles={(data.policy.label_roles || []).filter((id) => id !== "@identity")} />
    <StandingAccessReview key={"review-" + data.policy.version} url={url} members={roster}
      inspect={(id) => {
        const panel = personPanels.current.get(id);
        if (!panel) return;
        people.current.open = true;
        panel.open = true;
        panel.querySelector("summary").focus();
        panel.scrollIntoView?.({ block: "start" });
      }} />
    <details ref={people} open={!canAsk} className="min-w-0 rounded-md border p-3 text-sm">
      <summary className="cursor-pointer font-semibold">People, profiles and teams</summary>
      <div className="mt-3 grid min-w-0 gap-4">
        {canAsk && <AccountLink account={account} to="/user/agent?permissions=account" className="justify-self-start text-sm underline">Ask about account access</AccountLink>}
        <SourceAccessLookup key={data.policy.version} url={url} sources={
          (data.sources || []).filter((source) => !source.retired && Object.hasOwn(data.policy.source_ceiling || {}, source.name))
        } />
        <div className="grid gap-2 border-t pt-3">
          <h3 className="text-sm font-semibold">People</h3>
          {roster.map((member) => <PersonAccess key={member.membership_id} member={member}
            panelRef={(element) => {
              if (element) personPanels.current.set(member.membership_id, element);
              else personPanels.current.delete(member.membership_id);
            }}
            draftRole={membershipEdits[member.user_id]?.role}
            profileID={policy.assignments?.[member.membership_id] || ""}
            labels={labels} sources={labelSources} ceiling={ceiling} teams={teams}
            onRole={(role) => stageMember(member.user_id, { role })} onProfile={(profile) => assignProfile(member, profile)}
            onTeam={(teamID, rights) => changeTeamRights(teamID, member.membership_id, rights)} />)}
          {data.next_after_user && <Button className="justify-self-start" variant="outline" size="sm" disabled={loadMore.isPending}
            onClick={() => loadMore.mutate()}>Load more members</Button>}
          {loadMore.error && <p className="text-sm" role="alert">{loadMore.error.message}</p>}
          {Object.entries(membershipEdits).filter(([user]) => !existingUsers.has(user)).map(([user, staged]) =>
            <div key={user} className="grid gap-2 rounded-md border p-2 text-sm">
              <span>User {user} · Pending</span>
              <label className="grid gap-1">Account role
                <Select value={staged.role} onChange={(event) => stageMember(user, { ...staged, role: event.target.value })}>
                  <option value="member">Member</option><option value="admin">Account admin</option>
                </Select>
              </label>
              <label className="grid gap-1">Access profile
                <Select value={staged.label_id ?? "@default"} onChange={(event) => {
                  if (event.target.value === "@default") stageMember(user, { role: staged.role });
                  else stageMember(user, { ...staged, label_id: event.target.value });
                }}>
                  <option value="@default">Use account default</option>
                  <option value="">No data access</option>
                  {labels.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
                </Select>
              </label>
              <Button variant="ghost" size="sm" onClick={() => setMembershipEdits((current) => {
                const next = { ...current };
                delete next[user];
                return next;
              })}>Discard new member</Button>
            </div>)}
          <label className="grid gap-1 text-sm">Add by DeepORG user ID
            <Input value={newUser} onChange={(event) => setNewUser(event.target.value)} inputMode="numeric" />
          </label>
          <Button variant="outline" size="sm" className="justify-self-start"
            disabled={!/^[1-9][0-9]*$/.test(newUser) || existingUsers.has(newUser) || Object.hasOwn(membershipEdits, newUser)}
            onClick={() => { stageMember(newUser, { role: "member" }); setNewUser(""); }}>Add to draft</Button>
        </div>
        <label className="grid gap-1 text-sm">Account description
          <Textarea rows={2} maxLength={2000}
            value={policy.description || ""} onChange={(event) => edit({ description: event.target.value })} />
        </label>
        {data.can_manage_ceiling && <details className="rounded-md border p-3 text-sm">
          <summary className="cursor-pointer font-semibold">Account limits</summary>
          <div className="mt-3 grid gap-2">
            {(data.sources || []).map((source) => <SourceMode key={source.name} source={source} sources={ceiling}
              scope="Account source ceiling" onChange={(source_ceiling) => edit({ source_ceiling })} />)}
            <fieldset className="grid gap-1 text-sm">
              <legend>Data roles account admins can use in profiles</legend>
              {[...new Set([...(data.roles || []), ...(policy.label_roles || [])])].map((role) => <label className="flex gap-2" key={role}>
                <Input type="checkbox" checked={Boolean(policy.label_roles?.includes(role))} onChange={(event) => {
                  const roles = (policy.label_roles || []).filter((item) => item !== role);
                  edit({ label_roles: event.target.checked ? [...roles, role].sort() : roles });
                }} />
                {roleName(role)}{data.roles?.includes(role) ? "" : " (removed)"}
              </label>)}
            </fieldset>
            <p className="text-sm text-muted-foreground">Lowering source access reduces access in existing profiles. Removing a data role retires its profiles and clears their assignments.</p>
          </div>
        </details>}
        <details className="rounded-md border p-3 text-sm">
          <summary className="cursor-pointer font-semibold">Access profiles</summary>
          <div className="mt-3 grid gap-2">
            <label className="grid gap-1 text-sm">Access profile
              <Select value={label} onChange={(event) => setLabel(event.target.value)}>
                <option value="">Choose a profile</option>
                {labels.map((item) => <option value={item.id} key={item.id}>{item.name}</option>)}
              </Select>
            </label>
            {selectedLabel && data.can_define_labels && <>
              <label className="grid gap-1 text-sm">Profile name
                <Input maxLength={120} value={selectedLabel.name} onChange={(event) => changeLabel({ name: event.target.value })} />
              </label>
              <label className="grid gap-1 text-sm">Profile description
                <Textarea rows={2} maxLength={2000}
                  value={selectedLabel.description || ""} onChange={(event) => changeLabel({ description: event.target.value })} />
                <span className="text-xs text-muted-foreground">Members with this profile and their agents can read the name and description.</span>
              </label>
              <label className="grid gap-1 text-sm">Data role
                <Select value={selectedLabel.role} onChange={(event) => changeLabel({ role: event.target.value })}>
                  {!labelRoles.includes(selectedLabel.role) && <option value={selectedLabel.role} disabled>{roleName(selectedLabel.role)}</option>}
                  {labelRoles.map((role) => <option value={role} key={role}>{roleName(role)}</option>)}
                </Select>
              </label>
              {labelSources.map((source) => <SourceMode key={source.name}
                source={{ ...source, read_only: source.read_only || ceiling?.[source.name] === false }} sources={selectedLabel.sources}
                scope="Profile source access" onChange={(sources) => changeLabel({ sources })} />)}
              {Object.values(selectedLabel.sources).includes(true) && <p className="text-sm text-muted-foreground">
                The source and data role determine which tables and write operations this profile can use.
              </p>}
              <Button size="sm" variant="outline" className="justify-self-start" onClick={() => {
                const assignments = Object.fromEntries(Object.entries(policy.assignments || {}).filter(([, id]) => id !== label));
                edit({ labels: labels.filter((item) => item.id !== label), assignments,
                  default_label: policy.default_label === label ? "" : policy.default_label });
                setLabel("");
              }}>Remove profile</Button>
            </>}
            <label className="grid gap-1 text-sm">Default profile for new memberships
              <Select value={policy.default_label || ""} onChange={(event) => edit({ default_label: event.target.value })}>
                <option value="">No default</option>
                {labels.map((item) => <option value={item.id} key={item.id}>{item.name}</option>)}
              </Select>
            </label>
          </div>
        </details>
        <details className="rounded-md border p-3 text-sm">
          <summary className="cursor-pointer font-semibold">Teams</summary>
          <div className="mt-3 grid gap-2">
            <label className="grid gap-1 text-sm">Team
              <Select value={team} onChange={(event) => setTeam(event.target.value)}>
                <option value="">Choose a team</option>
                {teams.map((item) => <option value={item.id} key={item.id}>{item.name}</option>)}
              </Select>
            </label>
            {selectedTeam && <>
              <label className="grid gap-1 text-sm">Team name
                <Input maxLength={120} value={selectedTeam.name} onChange={(event) => changeTeam({ name: event.target.value })} />
              </label>
              <label className="grid gap-1 text-sm">Team description
                <Textarea rows={2} maxLength={2000}
                  value={selectedTeam.description || ""} onChange={(event) => changeTeam({ description: event.target.value })} />
              </label>
              <label className="grid gap-1 text-sm">Review topics (one per line)
                <Textarea rows={3} value={(selectedTeam.subjects || []).join("\n")}
                  onChange={(event) => changeTeam({ subjects: event.target.value.split("\n") })} />
              </label>
              {roster.filter((member) => membershipEdits[member.user_id]?.role !== "").map((member) => {
                const id = member.membership_id;
                return <TeamMemberRights key={id} name={member.email || "User " + member.user_id}
                  rights={selectedTeam.members?.[id]} onChange={(rights) => changeTeamRights(selectedTeam.id, id, rights)} />;
              })}
              <Button size="sm" variant="outline" className="justify-self-start" onClick={() => {
                changeTeam({ archived: true, members: {} }); setTeam("");
              }}>Archive team</Button>
            </>}
          </div>
        </details>
        <details className="rounded-md border p-3 text-sm">
          <summary className="cursor-pointer font-semibold">Add a profile or team</summary>
          <div className="mt-3 grid gap-2">
            <label className="grid gap-1 text-sm">{data.can_define_labels ? "New profile or team name" : "New team name"}
              <Input value={name} maxLength={48} onChange={(event) => setName(event.target.value)} />
            </label>
            <div className="flex flex-wrap gap-2">
              {data.can_define_labels && <Button size="sm" variant="outline" onClick={() => add("label")}
                disabled={!labelRoles.length || !validID.test(newID) || labels.some((item) => item.id === newID)}>Add profile</Button>}
              <Button size="sm" variant="outline" onClick={() => add("team")}
                disabled={!validID.test(newID) || policy.teams?.some((item) => item.id === newID)}>Add team</Button>
            </div>
          </div>
        </details>
        <label className="grid gap-1 border-t pt-3 text-sm">Change comment
          <Textarea rows={2} maxLength={1000} value={comment}
            onChange={(event) => setComment(event.target.value)} />
        </label>
        {reviewed && <AccessChangePreview preview={reviewed} />}
        {payload === review.variables && review.error && <p className="text-sm" role="alert">{review.error.message}</p>}
        <div className="flex items-center gap-2">
          {reviewed
            ? <Button size="sm" onClick={() => save.mutate({ ...batch, review: reviewed.review })}>Apply changes</Button>
            : <Button size="sm" disabled={!hasEdits} onClick={() => review.mutate(payload)}>Review changes</Button>}
          {hasEdits && <Button size="sm" variant="ghost" onClick={() => {
            setDraft(undefined);
            setBaseline(undefined);
            setMembershipEdits({});
            setComment("");
            review.reset();
            void client.invalidateQueries({ queryKey });
          }}>Discard changes</Button>}
        </div>
        <div className="grid gap-2 border-t pt-3">
          <Button className="justify-self-start" variant="outline" size="sm"
            onClick={() => setHistory((current) => current == null ? "" : undefined)}>Access history</Button>
          {history != null && <>
            {historyQuery.isLoading && <p role="status" className="text-sm">Loading history…</p>}
            {historyQuery.error && <p role="alert" className="text-sm">{historyQuery.error.message}</p>}
            {(historyQuery.data?.events || []).map((event) => <AuditEvent key={event.id} event={event} url={url} />)}
            {historyQuery.data?.next_before && <Button size="sm" variant="ghost" onClick={() => setHistory(historyQuery.data.next_before)}>Older changes</Button>}
            {history && <Button size="sm" variant="ghost" onClick={() => setHistory("")}>Latest changes</Button>}
          </>}
        </div>
        {saved && <p className="text-sm" role="status">Account access saved.</p>}
        {save.error && <p className="text-sm" role="alert">{save.error.message}</p>}
      </div>
    </details>
  </fieldset>;
}

function teamRightsLabel(rights) {
  return [rights.review && "reviewer", rights.publish && "publisher"].filter(Boolean).join(" and ") || "member";
}

function TeamMemberRights({ name, rights, onChange }) {
  return <div className="grid gap-2 rounded-md border p-2 text-sm">
    <label className="flex items-center gap-2">
      <Input type="checkbox" checked={Boolean(rights)} onChange={(event) => onChange(event.target.checked ? {} : null)} />
      {name}
    </label>
    {rights && <div className="flex flex-wrap gap-3 pl-5">
      <label className="flex items-center gap-1"><Input aria-label={"Review for " + name} type="checkbox" checked={Boolean(rights.review)}
        onChange={(event) => onChange({ ...rights, review: event.target.checked })} /> Review</label>
      <label className="flex items-center gap-1"><Input aria-label={"Publish for " + name} type="checkbox" checked={Boolean(rights.publish)}
        onChange={(event) => onChange({ ...rights, publish: event.target.checked })} /> Publish</label>
    </div>}
  </div>;
}

function PersonAccess({ panelRef, member, draftRole, profileID, labels, sources, ceiling, teams, onRole, onProfile, onTeam }) {
  const name = member.email || "User " + member.user_id;
  const role = draftRole ?? member.role;
  const profile = labels.find((label) => label.id === profileID);
  const eligible = sources.filter((source) => Object.hasOwn(profile?.sources || {}, source.name));
  const assignedTeams = teams.filter((team) => team.members?.[member.membership_id]);
  return <details ref={panelRef} className="rounded-md border p-3 text-sm">
    <summary className="cursor-pointer">
      <strong className="break-words">{name}</strong>
      <span className="text-muted-foreground"> · {role === "" ? "Removal staged" : profile?.name || "No access profile"}</span>
    </summary>
    <div className="mt-3 grid gap-3">
      <label className="grid gap-1">Account role
        <Select aria-label={"Account role for " + name} value={role} onChange={(event) => onRole(event.target.value)}>
          <option value="member">Member</option>
          <option value="admin">Account admin</option>
          <option value="">Remove from account</option>
        </Select>
      </label>
      {role !== "" && <>
        <label className="grid gap-1">Access profile
          <Select aria-label={"Access profile for user " + member.user_id} value={profileID} onChange={(event) => onProfile(event.target.value)}>
            <option value="">No data access</option>
            {labels.map((label) => <option key={label.id} value={label.id}>{label.name}</option>)}
          </Select>
        </label>
        {!!eligible.length && <>
          <ul>{eligible.map((source) => <li key={source.name}>
            {source.name} · {profile.sources[source.name] && ceiling[source.name] && !source.read_only ? "Write eligible" : "Read eligible"}
          </li>)}</ul>
          <p className="text-muted-foreground">{profile.role === "@identity" ? "The person’s verified data role and table and row rules apply." : "Table and row rules also apply."}</p>
        </>}
        <div>
          <h4 className="font-semibold">Teams</h4>
          {assignedTeams.length ? <ul>{assignedTeams.map((team) => <li key={team.id}>{team.name} · {teamRightsLabel(team.members[member.membership_id])}</li>)}</ul>
            : <p>No assigned teams.</p>}
        </div>
        {!!teams.length && <details>
          <summary className="cursor-pointer font-medium">Change team responsibilities</summary>
          <div className="mt-2 grid gap-2">
            {teams.map((team) => <TeamMemberRights key={team.id} name={team.name} rights={team.members?.[member.membership_id]}
              onChange={(rights) => onTeam(team.id, rights)} />)}
          </div>
        </details>}
      </>}
    </div>
  </details>;
}

function GrantImpact({ counts }) {
  const ending = [["tasks", "delegated task"], ["temporary", "temporary grant"], ["reports", "report definition"]]
    .filter(([key]) => counts[key] > 0)
    .map(([key, name]) => counts[key] + " " + name + (counts[key] === 1 ? "" : "s"));
  if (!ending.length) return <p>No tasks, temporary grants or report definitions will stop.</p>;
  return <p><strong>Access ending with this change · {ending.join(" · ")}</strong> Restoring the policy later won’t restart this access.</p>;
}

function AccessChangePreview({ preview }) {
  return <section className="grid gap-2 rounded-md border p-3 text-sm" aria-label="Access change preview">
    <h3 className="font-semibold">{preview.affected_members} {preview.affected_members === 1 ? "member affected" : "members affected"}</h3>
    {preview.permissions_stopped && <GrantImpact counts={preview.permissions_stopped} />}
    {!!preview.changed_profiles.length && <p>New or updated profiles · {preview.changed_profiles.join(", ")}</p>}
    {!!preview.retired_profiles.length && <p>Retired profiles · {preview.retired_profiles.join(", ")}</p>}
    {preview.default_changed && <p>The default profile for new members changes.</p>}
    {preview.limits_changed && <p>The account’s data limits change.</p>}
    {preview.teams_changed && <p>Team settings or rights change.</p>}
    {preview.details_changed && <p>The account description changes.</p>}
    {!!preview.invites_lost && <p>Pending invitations that will close or become unavailable · {preview.invites_lost}</p>}
    {!!preview.invites_restored && <p>Pending invitations that may become usable again · {preview.invites_restored}</p>}
    <ul className="grid gap-2">
      {preview.members.map((member) => <li key={member.user_id} className="border-t pt-2">
        <strong>User {member.user_id}</strong>
        {member.role_before !== member.role_after && <p>Account role · {member.role_before || "None"} → {member.role_after || "None"}</p>}
        <p>Access profile · {member.profile_before || "None"} → {member.profile_after || "None"}</p>
        {member.data_role_before !== member.data_role_after && <p>Data role · {roleName(member.data_role_before) || "None"} → {roleName(member.data_role_after) || "None"}</p>}
        {member.identity_roles_changed && <p>The roles this member may use with their verified identity change.</p>}
        {!!member.sources_lost?.length && <p>Source access removed · {member.sources_lost.join(", ")}</p>}
        {!!member.sources_gained?.length && <p>Source access added · {member.sources_gained.join(", ")}</p>}
        {!!member.writes_lost?.length && <p>Write eligibility removed · {member.writes_lost.join(", ")}</p>}
        {!!member.writes_gained?.length && <p>Write eligibility added · {member.writes_gained.join(", ")}</p>}
        {member.team_changed && <p>Team rights change.</p>}
        {member.team_rights_lost?.map((team, i) => <p key={i}>Removed · {team.name} {teamRightsLabel(team)}</p>)}
        {member.team_rights_gained?.map((team, i) => <p key={i}>Added · {team.name} {teamRightsLabel(team)}</p>)}
        {member.retained_team_rights?.map((team, i) => <p key={i}>Still assigned · {team.name} {teamRightsLabel(team)}</p>)}
      </li>)}
    </ul>
    {preview.members.length < preview.affected_members && <p>Showing the first {preview.members.length} affected members.</p>}
    <p className="text-muted-foreground">This preview covers account policy and pending invitations. Table and row access, bot and knowledge audiences, schedules, approvals and shares may need separate checks.</p>
  </section>;
}
