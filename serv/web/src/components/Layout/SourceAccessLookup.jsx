import React from "react";
import { useMutation } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { fetchJSON } from "@/services/graphql";

export default function SourceAccessLookup({ url, sources }) {
  const [source, setSource] = React.useState("");
  const [rows, setRows] = React.useState([]);
  const lookup = useMutation({
    mutationFn: (params) => fetchJSON(url + "?" + new URLSearchParams(params)),
    onSuccess: (result, params) => {
      setRows((current) => params.after_user ? [...current, ...result.members] : result.members);
    },
  });
  if (!sources.length) return null;
  return <details className="rounded-md border p-3 text-sm">
    <summary className="cursor-pointer font-semibold">Who has source access?</summary>
    <div className="mt-3 grid gap-2">
      <label className="grid gap-1">Source
        <Select value={source} disabled={lookup.isPending} onChange={(event) => {
          setSource(event.target.value);
          setRows([]);
          lookup.reset();
          if (event.target.value) lookup.mutate({ source: event.target.value });
        }}>
          <option value="">Choose a source</option>
          {sources.map((item) => <option key={item.name}>{item.name}</option>)}
        </Select>
      </label>
      {source && <p className="text-muted-foreground">This shows eligible profiles. Table, field and row rules still apply to each member.</p>}
      {lookup.isPending && <p role="status">Checking source access…</p>}
      {lookup.error && <><p role="alert">{lookup.error.message}</p>
        <Button size="sm" variant="outline" onClick={() => { setRows([]); lookup.mutate({ source }); }}>Refresh results</Button>
      </>}
      {!lookup.error && <ul>
        {rows.map((member) => <li key={member.membership_id} className="border-t py-1">
          User {member.user_id} · {member.profile} · {member.write_eligible ? "Write eligible" : "Read eligible"}
          {member.verified_identity_role && " · Depends on verified identity role"}
        </li>)}
      </ul>}
      {lookup.data && !lookup.data.next_after_user && !rows.length && <p>No eligible members found.</p>}
      {lookup.data?.next_after_user && <Button size="sm" variant="outline" className="justify-self-start"
        disabled={lookup.isPending} onClick={() => lookup.mutate({
          source, after_user: lookup.data.next_after_user, revision: lookup.data.revision,
        })}>Check more members</Button>}
    </div>
  </details>;
}
