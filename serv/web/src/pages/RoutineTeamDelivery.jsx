import { Results } from "./DocumentSheet";
import { openAccount } from "@/services/accounts";
import React from "react";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Users } from "@/components/icons";
import { useNavigate } from "@/app/router";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Textarea } from "@/components/ui/textarea";
import { errorText, fetchJSON } from "@/services/graphql";
import { openNotificationThread } from "@/services/notifications";
import { RoutinePlan } from "./Reviews";

export function RoutineTeamDelivery({ watch, viewer, account }) {
  const [open, setOpen] = React.useState(false);
  return <>
    <Button type="button" variant="ghost" size="sm" onClick={() => setOpen(true)}>
      <Users aria-hidden="true" /> Team delivery
    </Button>
    <Sheet open={open} onOpenChange={setOpen}>
      <SheetContent className="flex w-full flex-col overflow-y-auto sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>Team delivery</SheetTitle>
          <SheetDescription>{watch.name}. Send each scheduled report to teammates in Inbox.</SheetDescription>
        </SheetHeader>
        {open && <RecipientEditor key={viewer + ":" + watch.id} id={watch.id} viewer={viewer} account={account} />}
      </SheetContent>
    </Sheet>
  </>;
}

function RecipientEditor({ id, viewer, account }) {
  const key = ["routine-team-delivery", viewer, account, id];
  const path = "/api/v1/routines/delivery?watch=" + encodeURIComponent(id);
  const client = useQueryClient();
  const audience = useQuery({ queryKey: key, queryFn: () => fetchJSON(path, { account }), retry: false, gcTime: 0 });
  const [draft, setDraft] = React.useState(null);
  const text = draft ?? audience.data?.recipients?.join("\n") ?? "";
  const save = useMutation({
    mutationFn: () => fetchJSON(path, {
      account,
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        version: audience.data.version,
        recipients: text.split(/\r?\n/).map((email) => email.trim()).filter(Boolean),
      }),
    }),
    onSuccess: (items) => { client.setQueryData(key, items); setDraft(null); },
  });
  if (audience.isLoading) return <p className="px-5 py-3 text-sm" role="status">Loading recipients…</p>;
  if (audience.error) return <p className="px-5 py-3 text-sm" role="alert">{errorText(audience.error, "Couldn’t load recipients.")}</p>;
  return <form className="grid gap-4 px-5 pb-5" onSubmit={(event) => { event.preventDefault(); save.mutate(); }}>
    <label className="grid gap-2 text-sm font-medium">
      Teammate account emails
      <Textarea rows={5} maxLength={3500} value={text} disabled={save.isPending}
        onChange={(event) => { setDraft(event.target.value); save.reset(); }} />
    </label>
    <p className="text-sm text-muted-foreground">Enter one email per line, up to 12. Each teammate needs membership in this account and access to the same calculation. Remove an address to revoke its report links.</p>
    {save.error && <div className="grid gap-2 text-sm" role="alert">
      <p className="text-destructive">{errorText(save.error, "Couldn’t save recipients.")}</p>
      {save.error.status === 409 && <Button className="justify-self-start" type="button" variant="outline"
        onClick={() => { setDraft(null); save.reset(); void audience.refetch(); }}>Reload recipient list</Button>}
    </div>}
    {save.isSuccess && <p className="text-sm" role="status">Recipients saved.</p>}
    <Button type="submit" className="justify-self-start" disabled={draft === null || save.isPending || !audience.data}>
      {save.isPending ? "Saving…" : "Save recipients"}
    </Button>
  </form>;
}

export function InboxRoutineReport({ id, account, accessible = true, viewer, onClose }) {
  const navigate = useNavigate();
  const conversation = useMutation({
    mutationFn: () => openNotificationThread(id, account),
    onSuccess: (thread) => {
      const path = "/user/agent?thread=" + encodeURIComponent(thread.id);
      if (account) openAccount(account, path);
      else navigate(path);
    },
  });
  const report = useQuery({
    queryKey: ["inbox-routine-report", viewer, account, id],
    queryFn: () => fetchJSON("/api/v1/notifications/" + encodeURIComponent(id) + "/routine-report", { account }),
    enabled: Boolean(id) && accessible, retry: false, gcTime: 0, refetchOnWindowFocus: "always",
  });
  const result = accessible && !report.error && !report.isFetching ? report.data : null;
  const frozen = result?.document_report;
  const date = (value) => new Date(value).toLocaleString();
  return <Sheet open={Boolean(id)} onOpenChange={(open) => { if (!open) onClose(); }}>
    <SheetContent className={"flex w-full flex-col overflow-y-auto " + (frozen ? "sm:max-w-4xl" : "sm:max-w-lg")}>
      <SheetHeader>
        <SheetTitle>{frozen ? frozen.document.title : "Team routine report"}</SheetTitle>
        <SheetDescription>{frozen ? "This saved report is read-only." : "The approved calculation and its scheduled database reading."}</SheetDescription>
      </SheetHeader>
      <div className="grid min-w-0 gap-4 px-5 pb-5">
        {!accessible ? <p role="alert">This routine report is no longer available to you.</p>
          : report.isPending || report.isFetching ? <p role="status">Checking report access…</p>
          : report.error ? <p role="alert">{errorText(report.error, "This routine report is unavailable.")}</p>
          : frozen ? <Results view={frozen} />
          : result && <>
            <dl className="grid grid-cols-2 gap-4 rounded-lg bg-muted p-4">
              <div className="min-w-0">
                <dt className="text-sm text-muted-foreground">Scheduled reading</dt>
                <dd className="break-all text-2xl font-semibold tabular-nums">{result.value ?? "No value"}</dd>
                <dd className="text-xs text-muted-foreground"><time dateTime={result.scheduled_for}>{date(result.scheduled_for)}</time></dd>
              </div>
              {result.previous && <div className="min-w-0">
                <dt className="text-sm text-muted-foreground">Previous reading</dt>
                <dd className="break-all text-2xl font-semibold tabular-nums">{result.previous.value ?? "No value"}</dd>
                <dd className="text-xs text-muted-foreground"><time dateTime={result.previous.scheduled_for}>{date(result.previous.scheduled_for)}</time></dd>
              </div>}
            </dl>
            <RoutinePlan plan={result.plan} />
            {result.conversation_available && (
              <Button className="justify-self-start" type="button" disabled={conversation.isPending}
                onClick={() => conversation.mutate()}>
                {conversation.isPending ? "Opening conversation…" : "Ask about this report"}
              </Button>
            )}
            {conversation.error && <p role="alert">{errorText(conversation.error, "Couldn’t open the conversation.")}</p>}
          </>}
      </div>
    </SheetContent>
  </Sheet>;
}
