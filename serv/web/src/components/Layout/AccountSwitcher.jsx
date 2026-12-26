import React from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Building2 } from "lucide-react";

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
  const directory = bootstrap?.directory;
  const account = bootstrap?.account;
  if (!directory) return null;
  const accounts = directory.accounts || [];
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
          <Select value={account?.id || ""} onChange={(event) => openAccount(event.target.value)}>
            {!account && <option value="" disabled>Choose an account</option>}
            {accounts.map((item) => <option key={item.id} value={item.id}>{item.name} · {item.role}</option>)}
          </Select>
        </label>
        <p className="text-sm text-muted-foreground">Your DeepORG user ID is <code>{directory.user_id}</code>.</p>
        {account?.role === "admin" && !account.legacy && open && <Members account={account.id} />}
        {directory.can_create && open && <><CreateAccount /><MigrationPreview /></>}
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

function Members({ account }) {
  const url = "/api/v1/accounts/" + account + "/account-members";
  const [user, setUser] = React.useState("");
  const { data, error, refetch } = useQuery({
    queryKey: ["account-members", account], queryFn: () => fetchJSON(url), retry: false, gcTime: 0,
  });
  const update = useMutation({
    mutationFn: ({ method, id }) => fetchJSON(url + "?user_id=" + encodeURIComponent(id), { method }),
    onSuccess: (_, { method }) => { if (method === "POST") setUser(""); void refetch(); },
  });
  return <section className="grid gap-2" aria-label="Account members">
    <h3 className="text-sm font-semibold">Members</h3>
    <ul className="grid gap-1 text-sm">
      {(data?.members || []).map((member) => <li key={member.user_id} className="flex items-center justify-between gap-2">
        <span>User {member.user_id} · {member.role}</span>
        {member.role !== "admin" && <Button size="sm" variant="ghost" disabled={update.isPending}
          onClick={() => update.mutate({ method: "DELETE", id: member.user_id })}>Remove</Button>}
      </li>)}
    </ul>
    <form className="grid gap-2" onSubmit={(event) => { event.preventDefault(); update.mutate({ method: "POST", id: user }); }}>
      <label className="grid gap-2 text-sm">Add by DeepORG user ID
        <Input value={user} onChange={(event) => setUser(event.target.value)} inputMode="numeric" pattern="[1-9][0-9]*" required />
      </label>
      <Button className="justify-self-start" size="sm" disabled={!/^[1-9][0-9]*$/.test(user) || update.isPending}>Add member</Button>
    </form>
    {(update.error || error) && <p role="alert" className="text-sm">{(update.error || error).message}</p>}
  </section>;
}

function MigrationPreview() {
  const result = useMutation({ mutationFn: () => fetchJSON("/api/v1/setup/identity-migration") });
  return <section className="grid gap-3" aria-label="Identity migration">
    <h3 className="text-sm font-semibold">Identity migration preview</h3>
    <p className="text-sm text-muted-foreground">See which existing records could be linked to DeepORG IDs. The preview is read-only.</p>
    <Button className="justify-self-start" variant="outline" disabled={result.isPending} onClick={() => result.mutate()}>
      {result.isPending ? "Checking records…" : "Run preview"}
    </Button>
    {result.error && <p role="alert" className="text-sm">{result.error.message}</p>}
    {result.data && <>
      <dl className="grid grid-cols-3 gap-2 text-sm">
        {Object.entries(result.data.totals).map(([status, count]) => <div key={status} className="rounded-md bg-muted p-2">
          <dt className="capitalize">{status}</dt><dd>{count}</dd>
        </div>)}
      </dl>
      {result.data.groups.length > 0 && <div className="max-h-72 overflow-auto">
        <table className="w-full text-left text-xs">
          <thead><tr><th>Resource</th><th>Status</th><th>Account / user</th><th>Records</th></tr></thead>
          <tbody>{result.data.groups.map((row, index) => <tr key={index} className="border-t">
            <td className="py-1.5" title={row.legacy_owner || row.legacy_account}>{row.resource}</td>
            <td>{row.status}</td><td>{row.account_id || "—"} / {row.user_id || "—"}</td><td>{row.records}</td>
          </tr>)}</tbody>
        </table>
      </div>}
      {Object.entries(result.data.deferred || {}).some(([, count]) => count > 0) && <p className="text-xs text-muted-foreground">
        Records with stored scope hashes need separate mapping: {Object.entries(result.data.deferred).filter(([, count]) => count > 0).map(([name, count]) => name + " (" + count + ")").join(", ")}.
      </p>}
      {result.data.truncated && <p className="text-xs text-muted-foreground">Showing the first 500 groups. Totals include every group.</p>}
    </>}
  </section>;
}
