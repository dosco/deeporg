import React from "react";
import { useQuery } from "@/lib/query";
import { BlueprintDecision, BlueprintDetails } from "@/components/BlueprintDecision";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { fetchJSON } from "../services/graphql";
import { blueprintEndpoint, useBlueprintAction } from "./BlueprintFiles";

const stack = "grid min-w-0 gap-3 [overflow-wrap:anywhere]";

export function BlueprintChanges({ changes = [] }) {
  if (!changes.length) return null;
  return <dl className={stack}>
    {changes.map(change => <div key={change.field}>
      <dt className="font-medium">{change.field}</dt>
      <dd>{change.before} → {change.after}</dd>
    </div>)}
  </dl>;
}

export default function BlueprintTeamHistory({ release }) {
  const identity = useOperatorIdentity();
  const [open, setOpen] = React.useState(false);
  const [version, setVersion] = React.useState(release.version);
  const [cursor, setCursor] = React.useState("");
  const action = useBlueprintAction();
  const query = useQuery({
    queryKey: ["blueprint-team-history", operatorIdentityKey(identity), release.id, release.version, version, cursor],
    queryFn: () => fetchJSON(blueprintEndpoint + "?" + new URLSearchParams({ view: "team_history", id: release.id, version, after: cursor }), { account: identity.accountId }),
    enabled: open, staleTime: 0, retry: false,
  });
  const reviewed = action.data?.review;
  return <details className="min-w-0 rounded-lg border border-border p-3" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary className="cursor-pointer font-medium">Release history and adopters</summary>
    {open && <div className={stack + " mt-3"}>
      {query.error ? <p role="alert">{query.error.message}</p> : !query.data ? <p role="status">Loading release history…</p> : <>
        <label>Shared version
          <Select value={version} onChange={event => {
            setVersion(event.target.value);
            setCursor("");
            action.reset();
          }}>
            {query.data.versions.map((item, index) => <option key={item.team_origin.version} value={item.team_origin.version}>
              {index === 0 ? (release.withdrawn ? "Withdrawn version" : "Current version") : "Earlier version"} · {item.team_origin.version.slice(0, 12)}
            </option>)}
          </Select>
        </label>
        {(version !== release.version || release.withdrawn) && <>
          <BlueprintDecision effect={reviewed && "Publish these settings as a new shared release. Owners can adopt it from their private copies."}>
          <Button type="button" size="sm" className="justify-self-start" disabled={action.isPending} onClick={() => action.mutate({
            action: reviewed ? "rollback_team" : "review_team_rollback", team_share: { id: release.id, version: release.version },
            expected: version, ...(reviewed && { review: reviewed }),
          })}>{reviewed ? "Publish reviewed version" : "Compare with current"}</Button>
          </BlueprintDecision>
          {reviewed && <BlueprintDetails label="Compare release settings">
            <BlueprintChanges changes={action.data.changes} />
            {!action.data.changes?.length && <p>This version uses the same settings.</p>}
          </BlueprintDetails>}
        </>}
        {query.data.adopters?.length ? <ul className="grid gap-2" aria-label="Recorded adopters">
          {query.data.adopters.map(item => <li key={item.membership}>
            {item.mine ? "You" : item.email || ("Membership " + item.membership)}
            {!item.active && " · Former member"} · {new Date(item.at).toLocaleDateString()}
          </li>)}
        </ul> : <p>No adoptions were recorded for this version.</p>}
        {(cursor || query.data.next) && <div className="flex flex-wrap gap-2">
          {cursor && <Button type="button" variant="outline" size="sm" onClick={() => setCursor("")}>First page</Button>}
          {query.data.next && <Button type="button" variant="outline" size="sm" onClick={() => setCursor(query.data.next)}>More adopters</Button>}
        </div>}
        {action.error && <p role="alert">{action.error.message}</p>}
      </>}
    </div>}
  </details>;
}
