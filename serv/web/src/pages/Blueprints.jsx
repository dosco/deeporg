import React from "react";
import { useSearchParams } from "@/app/router";
import { useQuery } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { DataErrorState, EmptyState, LoadingState, PageHeader, SearchField } from "../components/ui";
import { listBots, listSkills } from "../services/agent";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { useBlueprintLibrary } from "./BlueprintFiles";
import BlueprintAgent from "./BlueprintAgent";
import BlueprintReport from "./BlueprintReport";
import BlueprintRunning from "./BlueprintRunning";
import BlueprintWorkflow from "./BlueprintWorkflow";
import { BlueprintTeamCard, useBlueprintTeams } from "./BlueprintTeam";
import { useExtensions } from "./LeadExtensions";
import StandingBlueprint, { revenueWorkflow, standingTemplates } from "./StandingBlueprint";

export default function Blueprints() {
  const identity = useOperatorIdentity();
  return <BlueprintLibrary key={operatorIdentityKey(identity)} identity={identity} />;
}

function BlueprintLibrary({ identity }) {
  const scope = operatorIdentityKey(identity);
  const extensions = useExtensions();
  const library = useBlueprintLibrary(!!extensions.data?.blueprint_library);
  const team = useBlueprintTeams(!!extensions.data?.blueprint_library);
  const bots = useQuery({ queryKey: ["bot-directory", scope], queryFn: () => listBots(identity.userId) });
  const skills = useQuery({ queryKey: ["agent-skills", scope], queryFn: () => listSkills(identity.userId) });
  const [params, setParams] = useSearchParams();
  const linkedView = params.get("view");
  const [view, setView] = React.useState(linkedView === "running" ? "running" : "mine");
  React.useEffect(() => {
    if (linkedView === "running") setView("running");
  }, [linkedView]);
  const [search, setSearch] = React.useState("");
  const [selected, setSelected] = React.useState("");
  const [standing, setStanding] = React.useState(null);
  const [workflow, setWorkflow] = React.useState(null);
  const selectedCheck = params.get("check") || "";
  const skillRequest = params.get("skill_request") || "";
  const clearSkillRequest = () => {
    if (skillRequest) setParams(next => {
      next.delete("skill_request");
      return next;
    }, { replace: true });
  };
  const drafts = library.data?.drafts || [];
  const shared = team.data?.releases || [];
  const releases = [...shared, ...(team.data?.archived || [])].filter(release => view === "organization" ? release.audience === "account" : release.audience !== "account");
  const sharing = library.data?.can_manage && {
    teams: team.data?.teams || [], canShare: team.data?.can_share, canPublishAccount: team.data?.can_publish_account,
  };
  const builtins = extensions.data?.blueprints || [];
  const monitorTypes = (extensions.data?.standing_blueprints || (extensions.data?.revenue_operations ? [revenueWorkflow] : []))
    .filter(workflow => standingTemplates[workflow]);
  const protocols = extensions.data?.blueprint_protocols;
  const matches = name => name.toLowerCase().replaceAll("-", " ").includes(search.trim().toLowerCase());
  const matchingReleases = releases.filter(release => matches((release.workflow || release.standing || release.blueprint).name));
  const monitorProps = { bots: bots.data || [], skills: skills.data || [], onRunning: () => {
    clearSkillRequest();
    setStanding(null);
    setView("running");
  } };

  const active = view === "mine" ? library : team;
  return <div className="grid min-w-0 gap-4">
    <PageHeader title="Blueprints" description="Set up reusable checks and ongoing work with your coworkers." />
    {view === "mine" && skillRequest && library.data && (!library.data.can_draft_recurring || bots.error || skills.error) &&
      <p role="alert">Setup is unavailable. Check your access to recurring Blueprints, bots and skills.</p>}
    {view === "mine" && (library.data?.can_save || library.data?.can_draft_policy) &&
      <BlueprintAgent key={selectedCheck + ":" + skillRequest} skillRequest={skillRequest} onClose={clearSkillRequest} selectedCheck={selectedCheck} canSave={library.data.can_save}
        canDraftPolicy={library.data.can_draft_policy} canDraftRecurring={library.data.can_draft_recurring && !!bots.data && !!skills.data} {...monitorProps} />}
    <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Blueprint libraries">
      <Button size="sm" variant={view === "mine" ? "secondary" : "ghost"} aria-pressed={view === "mine"} onClick={() => setView("mine")}>My Blueprints</Button>
      <Button size="sm" variant={view === "team" ? "secondary" : "ghost"} aria-pressed={view === "team"} onClick={() => setView("team")}>Team</Button>
      <Button size="sm" variant={view === "organization" ? "secondary" : "ghost"} aria-pressed={view === "organization"} onClick={() => setView("organization")}>Organization</Button>
      {(monitorTypes.length > 0 || library.data || builtins.length || protocols) && <Button size="sm" variant={view === "running" ? "secondary" : "ghost"} aria-pressed={view === "running"} onClick={monitorProps.onRunning}>Running</Button>}
      {view !== "running" && <SearchField aria-label="Search Blueprints" value={search} onChange={e => setSearch(e.target.value)} />}
    </div>
    {extensions.isPending ? <LoadingState /> : extensions.error ? <DataErrorState error={extensions.error} /> :
      view === "running" ? <>
        {(library.data || builtins.length > 0 || protocols) && <BlueprintRunning />}
        {monitorTypes.map(workflow => <StandingBlueprint key={workflow + ":running"} workflow={workflow} {...monitorProps} sharing={sharing} running />)}
      </> : view !== "mine" ? <>
        {active.isLoading && <LoadingState />}
        {active.error && <DataErrorState error={active.error} />}
        {!active.isLoading && !active.error && !matchingReleases.length &&
          <EmptyState title={search ? "No matching Blueprints" : view === "organization" ? "No organization Blueprints yet" : "No shared Blueprints yet"} />}
        {matchingReleases.map(release =>
          <BlueprintTeamCard key={release.id + release.version} release={release} drafts={drafts} canSave={library.data?.can_save}
            canManage={library.data?.can_manage} onUseStanding={monitorTypes.includes(release.standing?.workflow) ? selectedRelease => {
              setSearch("");
              setStanding(selectedRelease);
              setView("mine");
            } : undefined} onUseWorkflow={protocols ? selectedRelease => {
              setSearch("");
              setWorkflow(selectedRelease);
              setView("mine");
            } : undefined} onAdopt={name => {
            setSearch("");
            setSelected(name);
            setView("mine");
          }} />)}
      </> : <>
        {(bots.isLoading || skills.isLoading || active.isLoading) && <LoadingState />}
        {(bots.error || skills.error || active.error) && <DataErrorState error={bots.error || skills.error || active.error} />}
        {!builtins.length && !drafts.length && !monitorTypes.length && !protocols && <EmptyState title="No Blueprints available" />}
        {protocols && matches(workflow?.workflow.name || "build a workflow") && <BlueprintWorkflow key={workflow?.version || "workflow"}
          bots={bots.data || []} skills={skills.data || []} writes={extensions.data?.blueprint_actions} sharing={sharing}
          shared={workflow} onClear={() => setWorkflow(null)} />}
        {monitorTypes.filter(workflow => matches(standingTemplates[workflow].title)).map(workflow => {
          const adoption = standing?.standing.workflow === workflow ? standing : null;
          return <StandingBlueprint key={adoption?.version || workflow} workflow={workflow} {...monitorProps} sharing={sharing}
            shared={adoption} onClearShared={adoption ? () => setStanding(null) : undefined} />;
        })}
        {[...drafts.map(draft => ({ blueprint: draft.blueprint, draft })), ...builtins.map(blueprint => ({ blueprint }))].filter(({ blueprint }) => matches(blueprint.name)).map(({ blueprint, draft }) =>
          <BlueprintReport key={JSON.stringify([blueprint.name, draft?.digest, draft?.epoch, selected === blueprint.name])}
            item={{ blueprint, draft, name: blueprint.name.replaceAll("-", " "), description: "Check a published count of " + blueprint.metric.id.replaceAll("-", " ") + "." }}
            bots={bots.data || []} skills={skills.data || []} library={library.data} sharing={sharing}
            sharedReleases={shared} initialOpen={selected === blueprint.name} />)}
      </>}
  </div>;
}
