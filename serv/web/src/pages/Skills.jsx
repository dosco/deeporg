import React from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { DataErrorState, EmptyState, LoadingState, PageHeader, Panel } from "../components/ui";
import { addSkill, deleteSkill, listSkills, updateSkill } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { BookOpenText, Lock, Pencil, Plus, Save, Trash2, Users } from "lucide-react";
import { Button } from "@/components/ui/button";

const emptyDraft = { name: "", description: "", content: "" };

// Skills lists the instructions the agent follows for recurring work: the
// caller's own skills plus skills teammates shared with the account. The
// agent sees each skill's name and description, and loads the instructions
// when a request matches. Skills are gj_artifacts rows, read and written
// through GraphQL like any other.
const Skills = () => {
  const identityKey = operatorIdentityKey(useOperatorIdentity());
  const queryClient = useQueryClient();
  const skillsQuery = useQuery({ queryKey: ["agent-skills", identityKey], queryFn: listSkills });
  const [draft, setDraft] = React.useState(emptyDraft);
  const [editingID, setEditingID] = React.useState("");
  const refresh = () => queryClient.invalidateQueries({ queryKey: ["agent-skills"] });
  const reset = () => {
    setDraft(emptyDraft);
    setEditingID("");
  };

  const save = useMutation({
    mutationFn: (input) => (editingID ? updateSkill(editingID, input) : addSkill(input)),
    onSuccess: () => {
      reset();
      return refresh();
    },
  });
  const share = useMutation({ mutationFn: ({ id, tier }) => updateSkill(id, { tier }), onSuccess: refresh });
  const remove = useMutation({ mutationFn: deleteSkill, onSuccess: refresh });
  const error = save.error || share.error || remove.error;
  const ready = draft.name.trim() && draft.description.trim() && draft.content.trim();

  function handleSubmit(event) {
    event.preventDefault();
    if (ready) {
      save.mutate({ name: draft.name.trim(), description: draft.description.trim(), content: draft.content.trim() });
    }
  }

  function edit(skill) {
    setEditingID(skill.id);
    setDraft({ name: skill.name || "", description: skill.description || "", content: skill.content || "" });
  }

  const set = (field) => (event) => setDraft((current) => ({ ...current, [field]: event.target.value }));
  const skills = skillsQuery.data || [];
  return (
    <div className="grid max-w-3xl gap-6">
      <PageHeader
        title="Skills"
        description="Instructions the agent follows when a request matches."
      />
      <form className="compose-box grid p-2" onSubmit={handleSubmit}>
        <div className="grid border-b border-border sm:grid-cols-[minmax(0,15rem)_minmax(0,1fr)] sm:divide-x sm:divide-border">
          <input value={draft.name} onChange={set("name")} placeholder="Name" maxLength={64} aria-label="Skill name" className="compose-field px-4 py-2.5 font-medium text-heading" />
          <input
            value={draft.description}
            onChange={set("description")}
            placeholder="When to use it"
            maxLength={200}
            aria-label="Skill description"
            className="compose-field px-4 py-2.5"
          />
        </div>
        <textarea
          value={draft.content}
          onChange={set("content")}
          placeholder="Instructions the agent follows"
          rows={4}
          maxLength={8192}
          aria-label="Skill instructions"
          className="compose-field resize-y px-4 py-3"
        />
        <div className="flex items-center justify-between gap-3 pl-4">
          {error ? (
            <p className="text-sm text-destructive">{error.message}</p>
          ) : (
            <p className="text-xs text-muted-foreground">{editingID ? "Editing a saved skill." : "The agent sees the name and when to use it, and reads the instructions when a request matches."}</p>
          )}
          <div className="flex shrink-0 items-center gap-2">
              {editingID && (
                <Button type="button" variant="ghost" size="sm" onClick={reset}>
                  Cancel
                </Button>
              )}
              <Button type="submit" size="sm" disabled={!ready || save.isPending}>
                {editingID ? <Save aria-hidden="true" /> : <Plus aria-hidden="true" />}
                {editingID ? "Save" : "Add"}
              </Button>
          </div>
        </div>
      </form>
      <Panel title={skills.length ? `Saved · ${skills.length}` : "Saved"}>
        {skillsQuery.isLoading ? (
          <LoadingState />
        ) : skillsQuery.error ? (
          <DataErrorState error={skillsQuery.error} unavailableMessage="Couldn't load skills." />
        ) : skills.length === 0 ? (
          <EmptyState title="No skills yet" />
        ) : (
          <ul className="grid divide-y divide-border">
            {skills.map((skill) => (
              <li key={skill.id} className="flex flex-col gap-2 py-4 first:pt-1 last:pb-1 sm:flex-row sm:items-start sm:justify-between">
                <div className="flex min-w-0 gap-3">
                  <span aria-hidden="true" data-tone="blue" className="tone-dot mt-0.5 size-8"><BookOpenText className="size-4" strokeWidth={1.75} /></span>
                  <div className="grid min-w-0 gap-1">
                    <p className="text-[0.9375rem] font-medium text-heading">{skill.name}</p>
                    <p className="text-sm text-muted-foreground">{skill.description}</p>
                    <p className="mt-1 line-clamp-3 whitespace-pre-wrap break-words border-l-2 border-border pl-3 text-sm leading-6">{skill.content}</p>
                    <span className="mt-1 font-mono text-[0.6875rem] text-muted-foreground">
                      {skill.scope === "team" ? "team" : "personal"}{!skill.mine && " · shared by a teammate"}
                    </span>
                  </div>
                </div>
                {skill.mine && (
                  <div className="flex shrink-0 items-center gap-1">
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      disabled={share.isPending}
                      onClick={() => share.mutate({ id: skill.id, tier: skill.scope === "team" ? "observed" : "approved" })}
                    >
                      {skill.scope === "team" ? <Lock aria-hidden="true" /> : <Users aria-hidden="true" />}
                      {skill.scope === "team" ? "Make personal" : "Share with team"}
                    </Button>
                    <Button type="button" variant="ghost" size="icon-sm" aria-label="Edit skill" title="Edit" onClick={() => edit(skill)}>
                      <Pencil aria-hidden="true" />
                    </Button>
                    <Button type="button" variant="ghost" size="icon-sm" aria-label="Delete skill" title="Delete" className="text-muted-foreground hover:text-destructive" disabled={remove.isPending} onClick={() => remove.mutate(skill.id)}>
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

export default Skills;
