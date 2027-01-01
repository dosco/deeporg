import React from "react";
import { useMutation } from "@/lib/query";
import { Building2 } from "@/components/icons";
import { Link } from "@/app/router";

import AccountAccess from "./AccountAccess";
import AccessPlanner from "./AccessPlanner";
import MyAccess from "./MyAccess";
import { useConsole } from "./console-context";
import { Tooltip } from "@/components/ui/tooltip";
import { openAccount } from "@/services/accounts";
import { fetchJSON } from "@/services/graphql";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from "@/components/ui/sheet";

export default function AccountSwitcher() {
  const { bootstrap } = useConsole();
  const [open, setOpen] = React.useState(false);
  const [managed, setManaged] = React.useState("");
  const directory = bootstrap?.directory;
  const account = bootstrap?.account;
  if (!directory) return null;
  const accounts = directory.accounts || [];
  const managedAccounts = directory.managed_accounts || [];
  const canPlan = bootstrap.scope?.environment === "agentic" && !bootstrap.setup?.needs_model;
  const membershipAccount = directory.can_create
    ? (managed || account?.id || managedAccounts[0]?.id)
    : (account?.role === "admin" ? account.id : undefined);
  return <Sheet open={open} onOpenChange={setOpen}>
    <Tooltip label={account?.name ? `Accounts and access · ${account.name}` : "Choose account"}>
      <SheetTrigger as={Button} variant="rail" size="icon-sm"
        aria-label="Accounts and access"
        aria-description={account?.name}
        className="max-md:size-10"
      >
        <Building2 className="size-4" aria-hidden="true" />
      </SheetTrigger>
    </Tooltip>
    <SheetContent className="w-[min(32rem,100%)]">
      <SheetHeader>
        <SheetTitle>Accounts and access</SheetTitle>
        <SheetDescription>Choose the account you want to work in. Inbox shows items from all your accounts.</SheetDescription>
      </SheetHeader>
      <div className="mt-4 grid grid-cols-1 gap-5">
        <label className="grid gap-2 text-sm font-medium">Active account
          <Select value={account?.id || ""} disabled={!accounts.length} onChange={(event) => openAccount(event.target.value)}>
            {!account && <option value="" disabled>Choose an account</option>}
            {accounts.map((item) => <option key={item.id} value={item.id}>{item.name} · {item.role} · #{item.id}</option>)}
          </Select>
        </label>
        <p className="text-sm text-muted-foreground">Your DeepORG user ID is <code>{directory.user_id}</code>.</p>
        {account && open && canPlan && account.role !== "admin" && <AccessPlanner
          key={JSON.stringify([account.id, account.membership_id])} account={account.id} />}
        {account && open && <MyAccess
          key={JSON.stringify([account.id, account.membership_id, bootstrap.scope?.access_revision])}
          account={account} revision={bootstrap.scope?.access_revision} onAsk={() => setOpen(false)} />}
        {directory.can_create && managedAccounts.length > 0 && (
          <label className="grid gap-2 text-sm font-medium">Manage access in
            <Select value={membershipAccount || ""} onChange={(event) => setManaged(event.target.value)}>
              {managedAccounts.map((item) => <option key={item.id} value={item.id}>{item.name} · #{item.id}</option>)}
            </Select>
          </label>
        )}
        {membershipAccount && open && <React.Fragment key={membershipAccount}>
          <AccountAccess account={membershipAccount} canAsk={canPlan && accounts.some((item) => item.id === membershipAccount && item.role === "admin")} />
        </React.Fragment>}
        {directory.can_create && open && <CreateAccount />}
        {bootstrap.manage && <Link className="text-sm underline" to="/admin/setup" onClick={() => setOpen(false)}>Installation setup</Link>}
      </div>
    </SheetContent>
  </Sheet>;
}

function CreateAccount() {
  const [name, setName] = React.useState("");
  const [description, setDescription] = React.useState("");
  const [comment, setComment] = React.useState("");
  const create = useMutation({
    mutationFn: () => fetchJSON("/api/v1/accounts", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name, description, comment }),
    }),
    onSuccess: (result) => openAccount(result.id),
  });
  return <form className="grid gap-2" onSubmit={(event) => { event.preventDefault(); create.mutate(); }}>
    <label className="grid gap-2 text-sm font-medium">New account name
      <Input value={name} maxLength={120} onChange={(event) => setName(event.target.value)} required />
    </label>
    <label className="grid gap-1 text-sm">Description
      <Input value={description} maxLength={2000} onChange={(event) => setDescription(event.target.value)} />
    </label>
    <label className="grid gap-1 text-sm">Creation comment
      <Input value={comment} maxLength={1000} onChange={(event) => setComment(event.target.value)} />
    </label>
    <Button className="justify-self-start" disabled={!name.trim() || create.isPending}>Create account</Button>
    {create.error && <p role="alert" className="text-sm">{create.error.message}</p>}
  </form>;
}
