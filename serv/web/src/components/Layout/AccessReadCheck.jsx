import React from "react";
import { useMutation } from "@/lib/query";
import { fetchJSON } from "@/services/graphql";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";

const messages = {
  visible_row: "Verified a visible row.",
  no_visible_rows: "Read succeeded with no visible rows.",
  no_source_assigned: "No source assigned to your membership.",
  no_eligible_table: "No eligible table found in this check.",
  unsupported: "This source does not support the read check.",
  could_not_verify: "Could not verify a read from this source.",
};

export default function AccessReadCheck({ account, sources }) {
  const [selected, setSelected] = React.useState("");
  const [table, setTable] = React.useState("");
  const source = sources.find(item => item.name === selected)?.name || sources[0]?.name;
  const read = useMutation({
    mutationFn: ({ source, table }) => fetchJSON("/api/v1/accounts/" + account + "/access/check-read", {
      method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ source, table }),
    }),
  });

  if (!source) return <p>No source is available for a read check.</p>;
  return <form className="grid gap-3" onSubmit={event => { event.preventDefault(); read.mutate({ source, table }); }}>
    <label className="grid gap-1">Source
      <Select value={source} onChange={event => { setSelected(event.target.value); read.reset(); }}>
        {sources.map(item => <option key={item.name} value={item.name}>{item.name}</option>)}
      </Select>
    </label>
    <label className="grid gap-1">Table (optional)
      <Input value={table} maxLength={256} onChange={event => { setTable(event.target.value); read.reset(); }} />
    </label>
    <Button disabled={read.isPending} className="justify-self-start">{read.isPending ? "Checking…" : "Check my read access"}</Button>
    {read.data?.source === source && <p role="status">{messages[read.data.status] || messages.could_not_verify}</p>}
    {read.error && <p role="alert">{read.error.message}</p>}
  </form>;
}
