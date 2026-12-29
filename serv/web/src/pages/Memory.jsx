import React from "react";
import { Textarea } from "@/components/ui/textarea";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";

import { DataErrorState, EmptyState, LoadingState, PageHeader, Panel } from "../components/ui";
import { addMemory, deleteMemory, listMemories, updateMemory } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { Lock, Plus, Trash2, Users } from "@/components/icons";
import { DecisionMemory } from "./DecisionMemory";
import { workspaceServes } from "../app/workspaces";
import { useConsole } from "../components/Layout/console-context";
import { PersonalMetrics } from "./PersonalMetrics";
import { Button } from "@/components/ui/button";

// Memory lists the facts the agent recalls in every run: the caller's own
// personal memories plus team memories published to their account.
const Memory = () => {
  const { bootstrap } = useConsole();
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const queryClient = useQueryClient();
  const memoriesQuery = useQuery({ queryKey: ["agent-memories", identityKey], queryFn: listMemories });
  const [draft, setDraft] = React.useState("");
  const refresh = () => queryClient.invalidateQueries({ queryKey: ["agent-memories"] });

  const add = useMutation({ mutationFn: addMemory, onSuccess: () => { setDraft(""); return refresh(); } });
  const update = useMutation({ mutationFn: ({ id, patch }) => updateMemory(id, patch), onSuccess: refresh });
  const remove = useMutation({ mutationFn: deleteMemory, onSuccess: refresh });
  const error = add.error || update.error || remove.error;

  function handleSubmit(event) {
    event.preventDefault();
    if (draft.trim()) {
      add.mutate(draft.trim());
    }
  }

  const memories = memoriesQuery.data || [];
  return (
    <div className="ui-stack max-w-3xl">
      <PageHeader
        title="Memory"
        description="Manage the calculations and preferences DeepORG uses in your chats."
      />
      {workspaceServes(bootstrap, "user", "gj_review") && <DecisionMemory key={"decisions-" + identityKey} identityKey={identityKey} />}
      <PersonalMetrics key={identityKey} identityKey={identityKey} />
      <form className="compose-box grid gap-1 p-2" onSubmit={handleSubmit}>
        <Textarea compose
          value={draft}
          onChange={(event) => setDraft(event.target.value)}
          placeholder="Something the agent should remember, such as: keep my summaries short"
          aria-label="New memory"
          rows={2}
          maxLength={4096}
          className="resize-none px-4 pt-2.5"
        />
        <div className="flex items-center justify-between gap-3 pl-4">
          {error ? <p className="text-sm text-destructive">{error.message}</p> : <p className="text-xs text-muted-foreground">The agent recalls these every time it works.</p>}
          <Button type="submit" size="sm" className="shrink-0" disabled={!draft.trim() || add.isPending}><Plus aria-hidden="true" />Remember</Button>
        </div>
      </form>
      <Panel title="Facts and preferences">
        {memoriesQuery.isLoading ? (
          <LoadingState />
        ) : memoriesQuery.error ? (
          <DataErrorState error={memoriesQuery.error} unavailableMessage="Couldn't load memories." />
        ) : memories.length === 0 ? (
          <EmptyState title="No memories yet" />
        ) : (
          <ul className="grid divide-y divide-border">
            {memories.map((memory) => (
              <li key={memory.id} className="flex flex-col gap-2 py-3.5 first:pt-1 last:pb-1 sm:flex-row sm:items-start sm:justify-between">
                <div className="flex min-w-0 gap-3">
                  <span aria-hidden="true" data-tone={memory.scope === "team" ? "teal" : "amber"} className="tone-dot mt-0.5 size-8">
                    {memory.scope === "team" ? <Users className="size-4" strokeWidth={1.75} /> : <Lock className="size-4" strokeWidth={1.75} />}
                  </span>
                  <div className="grid min-w-0 gap-1">
                    <p className="whitespace-pre-wrap break-words text-[0.9375rem] leading-6 text-heading">{memory.content}</p>
                    <span className="font-mono text-[0.6875rem] text-muted-foreground">
                      {memory.scope === "team" ? "team" : "personal"}{!memory.mine && " · shared by a teammate"}
                    </span>
                  </div>
                </div>
                {memory.mine && (
                  <div className="flex shrink-0 items-center gap-1">
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      disabled={update.isPending}
                      onClick={() => update.mutate({ id: memory.id, patch: { tier: memory.scope === "team" ? "observed" : "approved" } })}
                    >
                      {memory.scope === "team" ? <Lock aria-hidden="true" /> : <Users aria-hidden="true" />}
                      {memory.scope === "team" ? "Make personal" : "Share with team"}
                    </Button>
                    <Button type="button" variant="ghost" size="icon-sm" aria-label="Delete memory" title="Delete" className="text-muted-foreground hover:text-destructive" disabled={remove.isPending} onClick={() => remove.mutate(memory.id)}>
                      <Trash2 aria-hidden="true" />
                    </Button>
                  </div>
                )}
              </li>
            ))}
          </ul>
        )}
      </Panel>
    </div>
  );
};

export default Memory;
