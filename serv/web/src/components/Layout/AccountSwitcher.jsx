import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Building2 } from "lucide-react";
import { Link } from "react-router-dom";

import { useConsole } from "./console-context";
import { openAccount } from "@/services/accounts";
import { fetchJSON } from "@/services/graphql";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";

export default function AccountSwitcher({ collapsed }) {
  const { bootstrap } = useConsole();
  const [open, setOpen] = React.useState(false);
  const [managed, setManaged] = React.useState("");
  const directory = bootstrap?.directory;
  const account = bootstrap?.account;
  if (!directory) return null;
  const accounts = directory.accounts || [];
  const managedAccounts = directory.managed_accounts || [];
  const membershipAccount = directory.can_create
    ? (managed || account?.id || managedAccounts[0]?.id)
    : (account?.role === "admin" ? account.id : undefined);
  return <Sheet open={open} onOpenChange={setOpen}>
    <SheetTrigger asChild>
      <Button variant="ghost" size="sm" className="min-w-0 justify-start md:mt-3" aria-label="Switch account">
        <Building2 aria-hidden="true" />
        <span className={collapsed ? "sr-only" : "max-w-32 truncate"}>{account?.name || "Choose account"}</span>
      </Button>
    </SheetTrigger>
    <SheetContent className="overflow-y-auto sm:max-w-lg">
      <SheetHeader>
        <SheetTitle>Accounts</SheetTitle>
        <SheetDescription>Choose the account you want to work in. Inbox shows items from all your accounts.</SheetDescription>
      </SheetHeader>
      <div className="grid gap-5 px-5 pb-5">
        <label className="grid gap-2 text-sm font-medium">Active account
          <Select value={account?.id || ""} disabled={!accounts.length} onChange={(event) => openAccount(event.target.value)}>
            {!account && <option value="" disabled>Choose an account</option>}
            {accounts.map((item) => <option key={item.id} value={item.id}>{item.name} · {item.role} · #{item.id}</option>)}
          </Select>
        </label>
        <p className="text-sm text-muted-foreground">Your DeepORG user ID is <code>{directory.user_id}</code>.</p>
        {directory.can_create && managedAccounts.length > 0 && (
          <label className="grid gap-2 text-sm font-medium">Manage members in
            <Select value={membershipAccount || ""} onChange={(event) => setManaged(event.target.value)}>
              {managedAccounts.map((item) => <option key={item.id} value={item.id}>{item.name} · #{item.id}</option>)}
            </Select>
          </label>
        )}
        {membershipAccount && open && <Members key={membershipAccount} account={membershipAccount} viewer={directory.user_id} />}
        {directory.can_create && open && <CreateAccount />}
        {bootstrap.manage && <Link className="text-sm underline" to="/admin/setup" onClick={() => setOpen(false)}>Installation setup</Link>}
      </div>
    </SheetContent>
  </Sheet>;
}

function CreateAccount() {
  const [name, setName] = React.useState("");
  const create = useMutation({
    mutationFn: () => fetchJSON("/api/v1/accounts", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name }),
    }),
    onSuccess: (result) => openAccount(result.id),
  });
  return <form className="grid gap-2" onSubmit={(event) => { event.preventDefault(); create.mutate(); }}>
    <label className="grid gap-2 text-sm font-medium">New account name
      <Input value={name} maxLength={120} onChange={(event) => setName(event.target.value)} required />
    </label>
    <Button className="justify-self-start" disabled={!name.trim() || create.isPending}>Create account</Button>
    {create.error && <p role="alert" className="text-sm">{create.error.message}</p>}
  </form>;
}

function Members({ account, viewer }) {
  const url = "/api/v1/accounts/" + account + "/account-members";
  const [user, setUser] = React.useState("");
  const [role, setRole] = React.useState("member");
  const queryClient = useQueryClient();
  const { data, error, refetch } = useQuery({
    queryKey: ["account-members", account], queryFn: () => fetchJSON(url), retry: false, gcTime: 0,
  });
  const update = useMutation({
    mutationFn: ({ method, id }) => {
      const params = new URLSearchParams({ user_id: id });
      if (method === "POST") params.set("role", role);
      return fetchJSON(url + "?" + params, { method });
    },
    onSuccess: (_, { method, id }) => {
      if (method === "POST") setUser("");
      if (id === viewer) void queryClient.invalidateQueries({ queryKey: ["console-bootstrap"] });
      void refetch();
    },
  });
  return <section className="grid gap-2" aria-label="Account members">
    <h3 className="text-sm font-semibold">Members</h3>
    <ul className="grid gap-1 text-sm">
      {(data?.members || []).map((member) => <li key={member.user_id} className="flex items-center justify-between gap-2">
        <span>User {member.user_id} · {member.role}</span>
        <Button size="sm" variant="ghost" disabled={update.isPending}
          aria-label={member.user_id === viewer ? "Remove my access" : "Remove user " + member.user_id}
          onClick={() => update.mutate({ method: "DELETE", id: member.user_id })}>Remove</Button>
      </li>)}
    </ul>
    <form className="grid gap-2" onSubmit={(event) => { event.preventDefault(); update.mutate({ method: "POST", id: user }); }}>
      <label className="grid gap-2 text-sm">Add by DeepORG user ID
        <Input value={user} onChange={(event) => setUser(event.target.value)} inputMode="numeric" pattern="[1-9][0-9]*" required />
      </label>
      <label className="grid gap-2 text-sm">Account role
        <Select value={role} onChange={(event) => setRole(event.target.value)}>
          <option value="member">Member</option>
          <option value="admin">Account admin</option>
        </Select>
      </label>
      <Button className="justify-self-start" size="sm" disabled={!/^[1-9][0-9]*$/.test(user) || update.isPending}>Save membership</Button>
    </form>
    {(update.error || error) && <p role="alert" className="text-sm">{(update.error || error).message}</p>}
  </section>;
}
