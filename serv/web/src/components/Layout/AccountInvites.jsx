import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { issueAccountInvite, listAccountInvites, revokeAccountInvite } from "@/services/accountInvites";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";

const emptyInvite = { email: "", role: "member", label_id: "", team_id: "", comment: "" };

export default function AccountInvites({ account, labels, teams }) {
  const client = useQueryClient();
  const [open, setOpen] = React.useState(false);
  const [invite, setInvite] = React.useState(emptyInvite);
  const [created, setCreated] = React.useState(null);
  const [withdrawing, setWithdrawing] = React.useState(null);
  const [comment, setComment] = React.useState("");
  const queryKey = ["account-invites", account];
  const pending = useQuery({
    queryKey,
    queryFn: () => listAccountInvites(account),
    enabled: open,
    retry: false,
    refetchInterval: open ? 10000 : false,
  });
  function refresh() {
    void client.invalidateQueries({ queryKey });
    void client.invalidateQueries({ queryKey: ["account-access-history", account] });
  }
  const issue = useMutation({
    mutationFn: () => issueAccountInvite(account, invite),
    onSuccess: (result) => {
      setCreated(result);
      setInvite(emptyInvite);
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
  const set = (field) => (event) => setInvite((current) => ({ ...current, [field]: event.target.value }));
  return <details className="rounded-md border p-3 text-sm" onToggle={(event) => setOpen(event.currentTarget.open)}>
    <summary className="cursor-pointer font-semibold">Invite to account</summary>
    {open && <div className="mt-3 grid gap-4">
      {pending.error ? <p role="alert">{pending.error.message}</p> : <>
        <form className="grid gap-2" onSubmit={(event) => {
          event.preventDefault();
          setCreated(null);
          issue.mutate();
        }}>
          <label className="grid gap-1">Teammate email
            <Input type="email" value={invite.email} onChange={set("email")} maxLength={254} required />
          </label>
          <label className="grid gap-1">Account role
            <Select value={invite.role} onChange={set("role")}>
              <option value="member">Member</option>
              <option value="admin">Account admin</option>
            </Select>
          </label>
          <label className="grid gap-1">Access label
            <Select value={invite.label_id} onChange={set("label_id")}>
              <option value="">No data access</option>
              {labels.map((label) => <option key={label.id} value={label.id}>{label.name}</option>)}
            </Select>
          </label>
          <label className="grid gap-1">Team
            <Select value={invite.team_id} onChange={set("team_id")}>
              <option value="">No team</option>
              {teams.filter((team) => !team.archived).map((team) => <option key={team.id} value={team.id}>{team.name}</option>)}
            </Select>
          </label>
          <label className="grid gap-1">Invitation comment
            <Input value={invite.comment} onChange={set("comment")} maxLength={1000} />
          </label>
          <Button className="justify-self-start" disabled={!invite.email.trim() || issue.isPending}>Create invite link</Button>
          {issue.error && <p role="alert">{issue.error.message}</p>}
        </form>
        {created && <label className="grid gap-1" role="status">Share this one-time link with {created.email}
          <Input aria-label="Account invite link" readOnly value={created.link} onFocus={(event) => event.target.select()} />
        </label>}
        {pending.isLoading && <p role="status">Loading invitations…</p>}
        {(pending.data?.invites || []).length > 0 && <section aria-label="Pending invitations" className="grid gap-2">
          <h3 className="font-semibold">Pending invitations</h3>
          <ul className="grid gap-2">
            {pending.data.invites.map((item) => <li key={item.id} className="grid gap-1 rounded-md border p-2">
              <strong className="break-all">{item.email}</strong>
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
              </form> : <Button size="sm" type="button" variant="secondary" className="justify-self-start"
                onClick={() => { setWithdrawing(item.id); setComment(""); revoke.reset(); }}>Revoke invitation</Button>}
            </li>)}
          </ul>
        </section>}
      </>}
    </div>}
  </details>;
}
