import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";

import { confirmAccountInvite, previewAccountInvite, listAccountInvites, revokeAccountInvite } from "@/services/accountInvites";
import { Button } from "@/components/ui/button";
import { CopyLine } from "@/components/ui/copy-button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";

const emptyInvite = { email: "", role: "member", label_id: "", team_id: "", comment: "" };

export default function AccountInvites({ account, accountName, labels, teams, defaultLabel, version, expanded = false, team, profile }) {
  const client = useQueryClient();
  const [open, setOpen] = React.useState(expanded);
  const [invite, setInvite] = React.useState(() => ({ ...emptyInvite, team_id: team || "", label_id: profile || "" }));
  const [created, setCreated] = React.useState(null);
  const [withdrawing, setWithdrawing] = React.useState(null);
  const [comment, setComment] = React.useState("");
  const queryKey = ["account-invites", account];
  const pending = useQuery({
    queryKey,
    queryFn: () => listAccountInvites(account),
    enabled: open,
    retry: false,
  });
  function refresh() {
    void client.invalidateQueries({ queryKey });
    void client.invalidateQueries({ queryKey: ["account-access-history", account] });
  }
  const review = useMutation({
    mutationFn: () => previewAccountInvite(account, {
      ...invite, version, label_id: invite.label_id === "@default" ? defaultLabel : invite.label_id,
    }),
  });
  const issue = useMutation({
    mutationFn: () => confirmAccountInvite(account, review.data),
    onError: () => { review.reset(); refresh(); },
    onSuccess: (result) => {
      setCreated(result);
      setInvite(emptyInvite);
      review.reset();
      refresh();
    },
  });
  const revoke = useMutation({
    mutationFn: (id) => revokeAccountInvite(account, id, comment),
    onSuccess: (_, id) => {
      if (created?.id === id) setCreated(null);
      setWithdrawing(null);
      setComment("");
      refresh();
    },
  });
  const set = (field) => (event) => {
    review.reset();
    setInvite((current) => ({ ...current, [field]: event.target.value }));
  };
  return <details open={expanded || undefined} className="access-section text-sm" onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary className="access-section-title cursor-pointer">{accountName ? "Invite to " + accountName : "Invite to account"}</summary>
    {open && <div className="mt-3 grid gap-4">
      {pending.error ? <p role="alert">{pending.error.message}</p> : <>
        <form className="access-form" onSubmit={(event) => {
          event.preventDefault();
          setCreated(null);
          review.mutate();
        }}>
          <label className="grid gap-1">Teammate email
            <Input type="email" value={invite.email} onChange={set("email")} maxLength={254} required />
          </label>
          <div className="access-form-pair">
            <label className="grid min-w-0 gap-1">Account role
              <Select aria-label="Account role" value={invite.role} onChange={set("role")}>
                <option value="member">Member</option>
                <option value="admin">Account admin</option>
              </Select>
            </label>
            <label className="grid min-w-0 gap-1">Access profile
              <Select aria-label="Access profile" value={invite.label_id} onChange={set("label_id")}>
                <option value="">No data access</option>
                {defaultLabel && <option value="@default">Use account default ({labels.find(item => item.id === defaultLabel)?.name || defaultLabel})</option>}
                {labels.map((label) => <option key={label.id} value={label.id}>{label.name}</option>)}
              </Select>
            </label>
          </div>
          <div className="access-form-pair">
            <label className="grid min-w-0 gap-1">Team
              <Select aria-label="Team" value={invite.team_id} onChange={set("team_id")}>
                <option value="">No team</option>
                {teams.filter((team) => !team.archived).map((team) => <option key={team.id} value={team.id}>{team.name}</option>)}
              </Select>
            </label>
            <label className="grid min-w-0 gap-1">Invitation comment
              <Input value={invite.comment} onChange={set("comment")} maxLength={1000} />
            </label>
          </div>
          <Button className="justify-self-start" disabled={!invite.email.trim() || review.isPending || issue.isPending}>Review invitation</Button>
          {review.error && <p role="alert">{review.error.message}</p>}
          {issue.error && <p role="alert">{issue.error.message}</p>}
        </form>
        {review.data && <section aria-label="Invitation review" className="access-soft-surface grid gap-2">
          <h3 className="font-semibold">Invite {review.data.email} to {accountName || "this account"}</h3>
          <p>{review.data.role === "admin" ? "Account admin can manage people and account access." : "Account member"}</p>
          <p>{review.data.profile?.name || "No data access"} · {teams.find(item => item.id === review.data.team_id)?.name || "No team"}</p>
          {review.data.profile && <>
            <ul>{Object.entries(review.data.profile.sources || {}).map(([name, write]) =>
              <li key={name}>{name} · {write ? "Write eligible" : "Read eligible"}</li>)}</ul>
            <p>Data role {review.data.profile.role}. Table, row and column rules apply.</p>
          </>}
          <p>{review.data.replaces && "This replaces the previous link. "}Share the new link privately. It expires in seven days.</p>
          {["localhost", "127.0.0.1", "[::1]"].includes(window.location.hostname) &&
            <p role="status">This server uses a local address. Teammates on another computer need a reachable address.</p>}
          <div className="flex flex-wrap gap-2">
            <Button type="button" onClick={() => issue.mutate()} disabled={issue.isPending || review.isPending}>Create invite link</Button>
            <Button type="button" variant="ghost" onClick={() => review.reset()} disabled={issue.isPending}>Keep editing</Button>
          </div>
        </section>}
        {created && <div className="grid gap-1" role="status">Share this one-time link with {created.email}
          <CopyLine label="Account invite link" text={created.link} />
          <span>Expires {new Date(created.expires_at * 1000).toLocaleDateString()}</span>
        </div>}
        {pending.isLoading && <p role="status">Loading invitations…</p>}
        {(pending.data?.invites || []).length > 0 && <section aria-label="Pending invitations" className="grid gap-2">
          <h3 className="font-semibold">Pending invitations</h3>
          <ul className="grid gap-2">
            {pending.data.invites.map((item) => <li key={item.id} className="access-list-row grid gap-1">
              <strong className="break-all">{item.email}</strong>
              <span>{item.role === "admin" ? "Account admin" : "Member"} · {labels.find(label => label.id === item.label_id)?.name ||
                (item.label_id ? "Profile unavailable" : "No data access")} · {teams.find(team => team.id === item.team_id && !team.archived)?.name ||
                (item.team_id ? "Team unavailable" : "No team")}</span>
              {item.needs_review && <span role="status">The profile or team changed. Review a replacement before sharing.</span>}
              <span className="text-xs text-muted-foreground">Expires {new Date(item.expires_at * 1000).toLocaleDateString()}</span>
              {withdrawing === item.id ? <form className="grid gap-1" onSubmit={(event) => { event.preventDefault(); revoke.mutate(item.id); }}>
                <label className="grid gap-1">Revocation comment
                  <Input value={comment} onChange={(event) => setComment(event.target.value)} maxLength={1000} />
                </label>
                <div className="flex gap-2">
                  <Button size="sm" variant="destructive" disabled={revoke.isPending}>Revoke link</Button>
                  <Button size="sm" type="button" variant="ghost" onClick={() => { setWithdrawing(null); setComment(""); revoke.reset(); }}>Cancel</Button>
                </div>
                {revoke.error && <p role="alert">{revoke.error.message}</p>}
              </form> : <div className="flex flex-wrap gap-2">
                <Button size="sm" type="button" variant="outline" onClick={() => {
                  setCreated(null);
                  review.reset();
                  setInvite({ ...emptyInvite, email: item.email, role: item.role, label_id: item.label_id || "", team_id: item.team_id || "" });
                }}>Replace link</Button>
                <Button size="sm" type="button" variant="secondary" className="justify-self-start"
                onClick={() => { setWithdrawing(item.id); setComment(""); revoke.reset(); }}>Revoke invitation</Button></div>}
            </li>)}
          </ul>
        </section>}
      </>}
    </div>}
  </details>;
}
