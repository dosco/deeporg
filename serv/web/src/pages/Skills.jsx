import React from "react";
import { Textarea } from "@/components/ui/textarea";
import { Input } from "@/components/ui/input";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { BookOpenText, Pencil, Plus, Save, Trash2, Upload } from "@/components/icons";

import { DataErrorState, EmptyState, LoadingState, PageHeader, Panel } from "../components/ui";
import { addSkill, changeSkillPublication, deleteSkill, listSkills, skillManagement, updateSkill } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { useConsole } from "../components/Layout/console-context";
import { Button } from "@/components/ui/button";
import SkillPublisher from "./SkillPublisher";

const emptyDraft = { name: "", description: "", content: "" };
const labels = { recommended: "Awaiting review", declined: "Declined" };
const published = (skill) => skill.scope === "team";
const skillState = (skill) => published(skill) ? "Shared" : labels[skill.status] || "Personal";

function SkillLibrary({ identity, identityKey, managed }) {
  const account = identity.accountId;
  const queryClient = useQueryClient();
  const skillsQuery = useQuery({ queryKey: ["agent-skills", identityKey], queryFn: () => listSkills(identity.userId) });
  const management = useQuery({
    queryKey: ["skill-management", identityKey],
    queryFn: () => skillManagement(account),
    enabled: managed,
  });
  const [draft, setDraft] = React.useState(emptyDraft);
  const [editing, setEditing] = React.useState(null);
  const [publishing, setPublishing] = React.useState(null);
  const fileInput = React.useRef(null);

  async function refresh() {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: ["agent-skills"] }),
      queryClient.invalidateQueries({ queryKey: ["skill-management"] }),
    ]);
  }

  function resetDraft() {
    setDraft(emptyDraft);
    setEditing(null);
  }

  const save = useMutation({
    mutationFn: (input) => editing ? updateSkill(editing.id, { ...input, revision: editing.revision }) : addSkill(input),
    onSuccess: () => {
      resetDraft();
      return refresh();
    },
  });
  const remove = useMutation({
    mutationFn: deleteSkill,
    onSuccess: (result, id) => {
      if (editing?.id === id) resetDraft();
      if (publishing?.id === id) setPublishing(null);
      return refresh();
    },
  });
  const publication = useMutation({
    mutationFn: ({ skill, action, audiences }) => managed
      ? changeSkillPublication(account, { action, id: skill.id, revision: skill.revision, audiences })
      : updateSkill(skill.id, { tier: action === "unpublish" ? "observed" : "approved", revision: skill.revision }),
    onSuccess: () => {
      setPublishing(null);
      return refresh();
    },
    onError: (error) => {
      if (error.status === 409) void refresh();
    },
  });
  const upload = useMutation({
    mutationFn: async (file) => {
      if (file.size > 16 * 1024) throw new Error("Choose a Markdown skill file under 16 KB.");
      return changeSkillPublication(account, { action: "import", markdown: await file.text() });
    },
    onSuccess: (imported) => setDraft((current) => ({
      name: imported.name || current.name,
      description: imported.description || current.description,
      content: imported.content,
    })),
  });

  function edit(skill) {
    upload.reset();
    save.reset();
    setEditing(skill);
    setDraft({ name: skill.name, description: skill.description, content: skill.content });
  }

  function startPublishing(skill) {
    publication.reset();
    setPublishing(skill);
  }

  function handleSubmit(event) {
    event.preventDefault();
    if (ready) save.mutate({ name: draft.name.trim(), description: draft.description.trim(), content: draft.content.trim() });
  }

  function readSkillFile(event) {
    const [file] = event.target.files;
    event.target.value = "";
    if (file) upload.mutate(file);
  }

  const set = (field) => (event) => setDraft((current) => ({ ...current, [field]: event.target.value }));
  const ready = draft.name.trim() && draft.description.trim() && draft.content.trim();
  const skills = skillsQuery.data || [];
  const canPublish = management.data?.can_publish;
  const managementError = publication.error && !publishing ? publication.error : management.error;
  const targets = management.data?.targets || [];
  const ownSkills = skills.filter((skill) => skill.mine);
  const sharedSkills = skills.filter((skill) => !skill.mine);
  // A stale review must be opened again before a newer revision can be published.
  const currentPublication = canPublish && publishing && [
    ...(management.data?.recommendations || []), ...(management.data?.published || []), ...ownSkills,
  ].some((skill) => skill.id === publishing.id && skill.revision === publishing.revision);

  return (
    <div className="ui-stack max-w-3xl">
      <PageHeader title="Skills" description="Instructions the lead agent can use when a request matches." />
      <a className="text-sm underline" href="/user/bots?extensions=1">Choose which bots use a skill or connect an MCP server</a>
      <form className="compose-box grid p-2" onSubmit={handleSubmit}>
        <fieldset disabled={save.isPending || upload.isPending} className="grid">
          <div className="grid border-b max-sm:divide-y sm:grid-cols-[minmax(0,15rem)_minmax(0,1fr)] sm:divide-x">
            <Input compose value={draft.name} onChange={set("name")} placeholder="Name" maxLength={64} aria-label="Skill name" className="px-4 py-2.5 font-medium text-heading" />
            <Input compose value={draft.description} onChange={set("description")} placeholder="When to use it" maxLength={200} aria-label="Skill description" className="px-4 py-2.5" />
          </div>
          <Textarea compose value={draft.content} onChange={set("content")} placeholder="Instructions the agent follows" rows={5} maxLength={8192} aria-label="Skill instructions" className="resize-y px-4 py-3" />
        </fieldset>
        {(save.error || upload.error) && <p role="alert" className="px-4 pb-2 text-sm text-destructive">{(save.error || upload.error).message}</p>}
        {editing && (published(editing) || editing.status === "recommended") && (
          <p className="px-4 pb-2 text-sm text-muted-foreground">Changing this skill returns it to personal and requires a new approval to share it.</p>
        )}
        <div className="flex flex-wrap items-center justify-between gap-2 px-2">
          <input ref={fileInput} type="file" accept=".md,.markdown,text/markdown" hidden onChange={readSkillFile} />
          <Button type="button" variant="ghost" size="sm" disabled={upload.isPending || save.isPending} onClick={() => fileInput.current?.click()}>
            <Upload aria-hidden="true" />{upload.isPending ? "Importing…" : "Import Markdown"}
          </Button>
          <div className="flex items-center gap-2">
            {editing && <Button type="button" variant="ghost" size="sm" onClick={resetDraft}>Cancel</Button>}
            <Button type="submit" size="sm" disabled={!ready || save.isPending || upload.isPending}>
              {editing ? <Save aria-hidden="true" /> : <Plus aria-hidden="true" />}
              {editing ? "Save skill" : "Add skill"}
            </Button>
          </div>
        </div>
      </form>
      {publishing && (
        <SkillPublisher key={`${publishing.id}:${publishing.revision}`} skill={publishing} account={account}
          targets={publishing.mine ? targets : targets.filter((target) => target.id === account)}
          pending={publication.isPending} error={publication.error}
          onCancel={() => { setPublishing(null); publication.reset(); }}
          onPublish={(audiences) => publication.mutate({ skill: publishing, action: "publish", audiences })}
          stale={!currentPublication} />
      )}
      {(managementError || remove.error) && <p role="alert" className="text-sm text-destructive">{(managementError || remove.error).message}</p>}
      <Panel title="Your skills">
        {skillsQuery.isLoading ? <LoadingState /> : skillsQuery.error ? (
          <DataErrorState error={skillsQuery.error} unavailableMessage="Couldn't load skills." />
        ) : ownSkills.length === 0 ? <EmptyState title="No personal skills yet" /> : (
          <ul className="grid divide-y divide-border">
            {ownSkills.map((skill) => (
              <SkillRow key={skill.id} skill={skill} detail={skillState(skill)}>
                {published(skill) ? (
                  <Button type="button" variant="ghost" size="sm" disabled={publication.isPending}
                    onClick={() => publication.mutate({ skill, action: "unpublish" })}>Make personal</Button>
                ) : skill.status === "recommended" ? (
                  <Button type="button" variant="ghost" size="sm" disabled={publication.isPending}
                    onClick={() => publication.mutate({ skill, action: "withdraw" })}>Withdraw recommendation</Button>
                ) : canPublish ? (
                  <Button type="button" variant="ghost" size="sm" disabled={publication.isPending} onClick={() => startPublishing(skill)}>Publish</Button>
                ) : (
                  <Button type="button" variant="ghost" size="sm" disabled={publication.isPending || management.isPending && managed}
                    onClick={() => publication.mutate({ skill, action: "recommend" })}>{managed ? "Recommend for sharing" : "Share with account"}</Button>
                )}
                <Button type="button" variant="ghost" size="icon-sm" aria-label={`Edit ${skill.name}`} onClick={() => edit(skill)}><Pencil aria-hidden="true" /></Button>
                <Button type="button" variant="ghost" size="icon-sm" aria-label={`Delete ${skill.name}`} disabled={remove.isPending}
                  onClick={() => remove.mutate(skill.id)}><Trash2 aria-hidden="true" /></Button>
              </SkillRow>
            ))}
          </ul>
        )}
      </Panel>
      {sharedSkills.length > 0 && (
        <Panel title="Shared with you">
          <ul className="grid divide-y divide-border">{sharedSkills.map((skill) => <SkillRow key={skill.id} skill={skill} />)}</ul>
        </Panel>
      )}
      {canPublish && (
        <>
          <Panel title="Recommended skills">
            {management.data.recommendations.length === 0 ? <EmptyState title="No recommendations to review" /> : (
              <ul className="grid divide-y divide-border">
                {management.data.recommendations.map((skill) => (
                  <SkillRow key={skill.id} skill={skill}>
                    <Button type="button" variant="ghost" size="sm" disabled={publication.isPending}
                      onClick={() => publication.mutate({ skill, action: "decline" })}>Decline</Button>
                    <Button type="button" size="sm" disabled={publication.isPending}
                      onClick={() => startPublishing({ ...skill, status: "recommended" })}>Review</Button>
                  </SkillRow>
                ))}
              </ul>
            )}
          </Panel>
          {management.data.published.length > 0 && (
            <Panel title="Published skills">
              <ul className="grid divide-y divide-border">
                {management.data.published.map((skill) => (
                  <SkillRow key={skill.id} skill={skill} detail={skillAudienceText(skill, targets)}>
                    <Button type="button" variant="ghost" size="sm" disabled={publication.isPending}
                      onClick={() => publication.mutate({ skill, action: "unpublish" })}>Unpublish</Button>
                    <Button type="button" variant="outline" size="sm" disabled={publication.isPending}
                      onClick={() => startPublishing({ ...skill, mine: ownSkills.some((own) => own.id === skill.id) })}>Edit audience</Button>
                  </SkillRow>
                ))}
              </ul>
            </Panel>
          )}
        </>
      )}
    </div>
  );
}

function skillAudienceText(skill, targets) {
  return skill.audiences.map((audience) => {
    const target = targets.find((entry) => entry.id === audience.account_id);
    const label = target?.labels.find((entry) => entry.id === audience.label_id);
    return label ? `${target.name} / ${label.name}` : target?.name;
  }).filter(Boolean).join(", ") || "No active audience";
}

function SkillRow({ skill, detail, children }) {
  return (
    <li className="flex flex-col gap-2 py-4 first:pt-1 last:pb-1 sm:flex-row sm:items-start sm:justify-between">
      <div className="flex min-w-0 gap-3">
        <span aria-hidden="true" data-tone="blue" className="tone-dot mt-0.5 size-8"><BookOpenText className="size-4" strokeWidth={1.75} /></span>
        <div className="grid min-w-0 gap-1">
          <p className="break-words font-medium text-heading">{skill.name || "Restricted skill"}</p>
          {skill.description && <p className="break-words text-sm text-muted-foreground">{skill.description}</p>}
          {skill.content && (
            <details className="text-sm">
              <summary className="cursor-pointer text-muted-foreground">Read instructions</summary>
              <p className="mt-2 whitespace-pre-wrap break-words border-l-2 border-border pl-3 leading-6">{skill.content}</p>
            </details>
          )}
          {detail && <span className="text-xs text-muted-foreground">{detail}</span>}
        </div>
      </div>
      {children && <div className="flex shrink-0 flex-wrap items-center gap-1">{children}</div>}
    </li>
  );
}

export default function Skills() {
  const identity = useOperatorIdentity();
  const identityKey = operatorIdentityKey(identity);
  const { bootstrap } = useConsole();
  return <SkillLibrary key={identityKey} identity={identity} identityKey={identityKey} managed={Boolean(bootstrap?.account_directory)} />;
}
