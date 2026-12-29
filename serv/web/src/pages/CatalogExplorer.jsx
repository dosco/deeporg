import React, { useMemo, useState } from "react";
import BusinessDefinitions from "./BusinessDefinitions";
import { useQuery } from "@/lib/query";

import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";
import { WorkflowLauncher } from "./WorkflowLauncher";
import { GraphQLBlock } from "@/components/graphql/GraphQLBlock";
import { graphqlRequest, parseJSON, relativeTime } from "../services/graphql";
import { Blocks, Braces, Columns3, Database, LifeBuoy, ShieldCheck, Table2, Waypoints, Workflow, Wrench } from "@/components/icons";

import { DataErrorState, EmptyState, FilterChips, LoadingState, PageHeader, Panel, SearchField, StatusPill } from "../components/ui";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";

const catalogQuery = (workflowsOnly, byId = false) => `query CatalogExplorer${byId ? "($id: String!)" : ""} {
  items: gj_catalog(where: { ${byId ? "id: { eq: $id }," : ""} kind: ${workflowsOnly ? '{ eq: "workflow" }' : '{ in: ["database", "table", "column", "relationship", "function", "query", "fragment", "capability", "system_capability", "workflow", "help"] }'} }, order_by: { kind: asc }, limit: 240) {
    id kind name title summary database_name schema_name table_name column_name source source_kind risk_level confidence sensitive sensitivity enabled capability_kind details_json evidence_json examples_json safety_json edges_json graphql_query graphql_mutation updated_at
  }
}`;

const kinds = ["all", "database", "table", "column", "relationship", "system_capability", "capability", "workflow", "help"];

// Each kind keeps one icon and colour wherever a catalog row shows it.
const kindLooks = {
  database: { icon: Database, tone: "blue" },
  table: { icon: Table2, tone: "teal" },
  column: { icon: Columns3, tone: "violet" },
  relationship: { icon: Waypoints, tone: "amber" },
  function: { icon: Braces, tone: "violet" },
  query: { icon: Braces, tone: "blue" },
  fragment: { icon: Braces, tone: "teal" },
  capability: { icon: Wrench, tone: "warm" },
  system_capability: { icon: ShieldCheck, tone: "warm" },
  workflow: { icon: Workflow, tone: "teal" },
  help: { icon: LifeBuoy, tone: "blue" },
};

function KindMark({ kind, className }) {
  const look = kindLooks[kind] || { icon: Blocks, tone: "blue" };
  const Icon = look.icon;
  return (
    <span data-tone={look.tone} className={className}>
      <span aria-hidden="true" className="tone-dot size-7"><Icon className="size-3.5" strokeWidth={1.75} /></span>
      <span>{formatKind(kind || "")}</span>
    </span>
  );
}

const CatalogExplorer = ({ initialKind = "all", title = "Catalog", description }) => {
  // A view of one kind (Workflows) shows only that kind: no kind chips or column.
  const fixed = initialKind !== "all";
  const [review, setReview] = useState(false);
  const [kind, setKind] = useState(initialKind);
  const [search, setSearch] = useState("");
  const [selection, setSelection] = useState(null);
  const operator = useOperatorIdentity();
  const identity = operatorIdentityKey(operator);
  const { data, isLoading, error } = useQuery({
    queryKey: ["catalog-explorer", identity, initialKind],
    queryFn: () => graphqlRequest(catalogQuery(initialKind === "workflow"), {}, operator.accountId),
    staleTime: 60000,
  });
  const items = error ? [] : data?.data?.items || [];
  const selectedId = selection?.identity === identity && !error ? selection.id : null;
  const localCard = items.find(item => item.id === selectedId);
  // A quality finding may refer to a table outside the first catalog page.
  const remote = useQuery({
    queryKey: ["catalog-explorer", identity, "card", selectedId],
    queryFn: () => graphqlRequest(catalogQuery(false, true), { id: selectedId }, operator.accountId),
    enabled: Boolean(selectedId && !localCard), retry: false, staleTime: 0,
  });
  const selected = localCard || (selectedId && !remote.error && remote.data?.data?.items?.find(item => item.id === selectedId));
  const filtered = useMemo(() => {
    const term = search.trim().toLowerCase();
    return items.filter((item) => {
      if (kind !== "all" && item.kind !== kind) {
        return false;
      }
      if (!term) {
        return true;
      }
      return [item.name, item.title, item.summary, item.database_name, item.table_name, item.column_name, item.source, item.source_kind]
        .filter(Boolean)
        .some((value) => String(value).toLowerCase().includes(term));
    });
  }, [items, kind, search]);
  const total = fixed ? items.filter((item) => item.kind === initialKind).length : items.length;
  const columns = fixed ? "lg:grid-cols-[minmax(0,1fr)_minmax(9rem,0.7fr)_7rem]" : "lg:grid-cols-[10.5rem_minmax(0,1fr)_minmax(9rem,0.7fr)_7rem]";
  const kindOptions = useMemo(() => {
    const counts = new Map();
    items.forEach((item) => counts.set(item.kind, (counts.get(item.kind) || 0) + 1));
    return kinds
      .filter((value) => value === "all" || counts.has(value) || value === kind)
      .map((value) => ({ value, label: formatKind(value), count: value === "all" ? items.length : counts.get(value) || 0 }));
  }, [items, kind]);

  return (
    <div className="ui-stack max-w-6xl">
      <PageHeader
        title={title}
        description={description}
      />

      <div className="grid gap-3">
        <SearchField aria-label={`Search ${title.toLowerCase()}`} value={search} onChange={(event) => setSearch(event.target.value)} placeholder={fixed ? `Search ${title.toLowerCase()}` : "Search tables, columns and tools"} />
        {!fixed && <FilterChips label="Catalog row kind" value={kind} options={kindOptions} onChange={setKind} />}
      </div>

      {!fixed && !error && <details onToggle={e => setReview(e.currentTarget.open)}>
        <summary className="cursor-pointer text-sm font-medium">Definitions and quality checks</summary>
        {review && <div className="pt-3"><BusinessDefinitions key={identity} identity={identity} account={operator.accountId} cards={items} onSelect={id => setSelection({ id, identity })} /></div>}
      </details>}
      {selectedId && !selected && <p role="status">{remote.isLoading ? "Loading card…" : "This card is unavailable."}</p>}
      <Panel>
        {isLoading ? (
          <LoadingState />
        ) : error ? (
          <DataErrorState
            error={error}
            permissionMessage="Your role needs catalog.read to see this."
            unavailableMessage="Couldn't load the catalog."
          />
        ) : filtered.length ? (
          <div className="grid grid-cols-1 divide-y">
            <div className={`hud-label hidden gap-4 pb-2 lg:grid ${columns}`}>
              {!fixed && <span>Kind</span>}<span>Name · {filtered.length} of {total}</span><span>Location</span><span>Status</span>
            </div>
            {filtered.map((item, index) => (
              <CatalogRow key={`${item.kind}:${item.id || item.name || item.title || "row"}:${index}`} item={item} onOpen={(row) => setSelection({ id: row.id, identity })} fixed={fixed} columns={columns} />
            ))}
          </div>
        ) : (
          <EmptyState title="No matches" />
        )}
      </Panel>
      <Sheet open={Boolean(selected)} onOpenChange={(open) => !open && setSelection(null)}>
        <SheetContent side="right" className="grid w-[44rem] grid-cols-1 grid-rows-[auto_minmax(0,1fr)]">
          {selected && <CatalogInspector key={identity + selected.id} item={selected} cards={items} identity={identity} account={operator.accountId} />}
        </SheetContent>
      </Sheet>
    </div>
  );
};

const CatalogRow = ({ item, onOpen, fixed, columns }) => {
  const details = parseJSON(item.details_json, {});
  const location = [item.database_name, item.schema_name, item.table_name, item.column_name].filter(Boolean).join(".");
  return (
    <button type="button" onClick={() => onOpen(item)} className={`grid w-full grid-cols-[auto_minmax(0,1fr)] items-center gap-x-3 gap-y-1 py-3 text-left transition-colors hover:bg-accent focus-visible:bg-accent lg:gap-4 ${columns}`}>
      {fixed ? (
        <KindMark kind={item.kind} className="flex items-center text-xs text-muted-foreground lg:hidden [&>span:last-child]:hidden" />
      ) : (
        <KindMark kind={item.kind} className="flex items-center gap-2.5 text-xs text-muted-foreground [&>span:last-child]:hidden lg:[&>span:last-child]:inline" />
      )}
      <div className="flex min-w-0 items-center gap-3">
        {fixed && <KindMark kind={item.kind} className="hidden shrink-0 lg:flex [&>span:last-child]:hidden" />}
        <div className="min-w-0">
        <p className="truncate text-sm font-medium text-heading">{item.title || item.name || item.id}</p>
        {item.summary && <p className="mt-0.5 line-clamp-2 text-xs lg:line-clamp-1 text-muted-foreground">{item.summary}</p>}
        </div>
      </div>
      <span className="hidden truncate font-mono text-[0.6875rem] text-muted-foreground lg:block">{location || item.source || details?.root || ""}</span>
      <span className="col-start-2 empty:hidden lg:col-start-auto">{typeof item.enabled === "boolean" ? <StatusPill status={item.enabled ? "enabled" : "disabled"} /> : item.risk_level ? <StatusPill severity={item.risk_level} /> : null}</span>
    </button>
  );
};

const CatalogInspector = ({ item, cards, identity, account }) => {
  const details = parseJSON(item.details_json, {});
  const evidence = parseJSON(item.evidence_json, null);
  const examples = parseJSON(item.examples_json, []);
  const safety = parseJSON(item.safety_json, null);
  const location = [item.database_name, item.schema_name, item.table_name, item.column_name].filter(Boolean).join(".");
  const query = item.graphql_query || item.graphql_mutation || exampleText(examples?.[0]);
  const heading = item.title || item.name || item.id;
  const metadata = [
    ["Location", location === heading ? "" : location],
    ["Source", item.source],
    ["Source kind", item.source_kind],
    ["Risk", item.risk_level],
    ["Sensitivity", item.sensitivity],
    ["Confidence", item.confidence],
    ["Updated", item.updated_at ? relativeTime(item.updated_at) : ""],
  ].filter(([, value]) => value != null && value !== "");
  return (
    <>
      <SheetHeader>
        <div className="flex flex-wrap items-center gap-2"><KindMark kind={item.kind} className="hud-label flex items-center gap-2" />{typeof item.enabled === "boolean" && <StatusPill status={item.enabled ? "enabled" : "disabled"} />}</div>
        <SheetTitle className="mt-2 text-xl">{heading}</SheetTitle>
        <SheetDescription className={item.summary ? undefined : "sr-only"}>{item.summary || "Catalog details"}</SheetDescription>
      </SheetHeader>
      <div className="min-h-0 overflow-y-auto border-t pt-4">
        {metadata.length > 0 && (
          <dl className="grid gap-2 text-sm">
            {metadata.map(([label, value]) => <div key={label} className="grid grid-cols-[min(8rem,40%)_minmax(0,1fr)] gap-3"><dt className="text-muted-foreground">{label}</dt><dd className="min-w-0 break-words font-medium">{String(value)}</dd></div>)}
          </dl>
        )}
        {item.kind === "workflow" && item.name && <WorkflowLauncher key={item.name} name={item.name} />}
        {query && <div className="mt-6"><GraphQLBlock value={query} editable /></div>}
        {["table", "column"].includes(item.kind) && <BusinessDefinitions card={item} cards={cards} identity={identity} account={account} />}
        {Object.keys(details || {}).length > 0 && <InspectorSection title="Details"><JSONBlock value={details} /></InspectorSection>}
        {hasInspectorValue(evidence) && <InspectorSection title="Evidence"><JSONBlock value={evidence} /></InspectorSection>}
        {hasInspectorValue(safety) && <InspectorSection title="Safety"><JSONBlock value={safety} /></InspectorSection>}
      </div>
    </>
  );
};

const InspectorSection = ({ title, children }) => (
  <section className="mt-(--gutter)">
    <h3 className="hud-label mb-3">{title}</h3>
    {children}
  </section>
);

const JSONBlock = ({ value }) => <pre className="overflow-auto whitespace-pre-wrap break-words rounded-2xl bg-card p-4 font-mono text-xs leading-5 border"><code>{JSON.stringify(value, null, 2)}</code></pre>;

function hasInspectorValue(value) {
  if (Array.isArray(value)) {
    return value.length > 0;
  }
  if (value && typeof value === "object") {
    return Object.keys(value).length > 0;
  }
  return value != null && value !== "";
}

function exampleText(example) {
  if (!example) {
    return "";
  }
  if (typeof example === "string") {
    return example;
  }
  return example.query || example.name || JSON.stringify(example);
}

function formatKind(value) {
  return value
    .split("_")
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(" ");
}

export default CatalogExplorer;
