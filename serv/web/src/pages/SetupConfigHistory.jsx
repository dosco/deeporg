import React, { useId, useState } from "react";

import { LoadingState, Panel } from "@/components/ui";
import { Button } from "@/components/ui/button";
import { Modal } from "@/components/ui/modal";
import { useQuery, useQueryClient } from "@/lib/query";
import { errorText } from "@/services/graphql";
import { restoreSetupConfig, setupConfigHistory, waitForRestart } from "@/services/session";

export default function SetupConfigHistory({ onRestarted }) {
  const [open, setOpen] = useState(false);
  const [before, setBefore] = useState("");
  const [selection, setSelection] = useState(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const title = useId();
  const description = useId();
  const queryClient = useQueryClient();
  const history = useQuery({
    queryKey: ["setup-history", before],
    queryFn: ({ signal }) => setupConfigHistory(before, signal),
    enabled: open,
  });
  const { current_revision, active_revision, revisions = [], next_before } = history.data || {};
  const caughtUp = current_revision === active_revision;

  async function restore() {
    if (pending || !selection) return;
    setPending(true);
    setError("");
    setNotice("");
    try {
      const reply = await restoreSetupConfig(selection.revision, selection.version);
      setSelection(null);
      setBefore("");
      setNotice(`Settings restored as revision ${reply.revision}.`);
      if (reply.restarting) {
        await waitForRestart({ boot: reply.boot, restarting: true });
        onRestarted();
      } else {
        await queryClient.invalidateQueries({ queryKey: ["setup-history"] });
        await queryClient.invalidateQueries({ queryKey: ["setup-details"] });
      }
    } catch (err) {
      setError(errorText(err, "Could not restore settings."));
      if (err.status === 409) {
        setSelection(null);
        setBefore("");
        await queryClient.invalidateQueries({ queryKey: ["setup-history"] });
      }
    } finally {
      setPending(false);
    }
  }

  function closeConfirmation() {
    if (!pending) {
      setSelection(null);
      setError("");
    }
  }

  return (
    <Panel title="Settings history">
      {!open && <Button type="button" variant="secondary" onClick={() => setOpen(true)}>View history</Button>}
      {open && history.isLoading && <LoadingState />}
      {open && history.error && <p role="alert" className="text-sm text-destructive">{errorText(history.error)}</p>}
      {open && !history.error && history.data && (
        <div className="space-y-3">
          {!caughtUp && <p role="status" className="text-sm text-muted-foreground">
            This server is still running an earlier revision. Refresh the history after it reloads the current settings.
          </p>}
          {revisions.length === 0 && <p className="text-sm text-muted-foreground">No settings revisions have been recorded.</p>}
          {revisions.length > 0 && (
            <ul className="divide-y divide-border">
              {revisions.map(row => (
                <li key={row.revision} className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-2 text-sm">
                  <div>
                    <div className="font-medium">
                      Revision {row.revision}{row.revision === current_revision && " (current)"}
                    </div>
                    <div className="text-muted-foreground">
                      <time dateTime={row.changed_at}>{new Date(row.changed_at).toLocaleString()}</time>
                      {row.restored_from && ` · Restored from revision ${row.restored_from}`}
                    </div>
                  </div>
                  {row.revision !== current_revision && (
                    <Button type="button" variant="secondary" size="sm" aria-label={`Restore revision ${row.revision}`}
                      disabled={!caughtUp || pending}
                      onClick={() => {
                        setError("");
                        setNotice("");
                        setSelection({ revision: row.revision, version: current_revision });
                      }}>
                      Restore
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}
          {(!caughtUp || before || next_before) && <div className="flex flex-wrap gap-2">
            {!caughtUp && <Button variant="ghost" onClick={() => history.refetch()}>Refresh history</Button>}
            {before && <Button variant="ghost" onClick={() => setBefore("")}>Latest revisions</Button>}
            {next_before && <Button variant="ghost" onClick={() => setBefore(next_before)}>Older revisions</Button>}
          </div>}
        </div>
      )}
      {notice && <p role="status" className="mt-2 text-sm">{notice}</p>}
      {!selection && error && <p role="alert" className="mt-2 text-sm text-destructive">{error}</p>}
      {selection && <Modal onDismiss={closeConfirmation} aria-labelledby={title} aria-describedby={description}>
        <div className="pointer-events-none grid min-h-full place-items-center p-4">
          <div className="pointer-events-auto w-full max-w-md space-y-4 rounded-lg border bg-card p-5 shadow-lg">
            <h2 id={title} className="text-lg font-semibold">Restore revision {selection.revision}?</h2>
            <p id={description} className="text-sm text-muted-foreground">
              This saves a new revision using the earlier installation settings. It can change database connections, data access, and model settings.
            </p>
            {error && <p role="alert" className="text-sm text-destructive">{error}</p>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" disabled={pending} onClick={closeConfirmation}>Cancel</Button>
              <Button type="button" disabled={pending} onClick={restore}>{pending ? "Restoring…" : "Confirm restore"}</Button>
            </div>
          </div>
        </div>
      </Modal>}
    </Panel>
  );
}
