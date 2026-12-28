import React, { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";

import { errorText, graphqlRequest, parseJSON } from "../services/graphql";
import { ArrowRightLeft, Database, FileCode2, SquareFunction } from "@/components/icons";

import { DataErrorState, EmptyState, FilterChips, LoadingState, PageHeader, Panel, SearchField } from "../components/ui";

const codeQuery = `query CodeInsight {
  rows: gj_code(where: { kind: { in: ["file", "symbol", "reference", "db_reference"] } }, order_by: { path: asc }, limit: 160) {
    id kind name title summary path language hash symbol_kind qualified_name signature doc db_object_id database_name schema_name table_name column_name start_row start_col end_row end_col details_json updated_at
  }
}`;

const kinds = ["all", "file", "symbol", "reference", "db_reference"];

const kindLooks = {
  file: { icon: FileCode2, tone: "blue", label: "File" },
  symbol: { icon: SquareFunction, tone: "violet", label: "Symbol" },
  reference: { icon: ArrowRightLeft, tone: "teal", label: "Reference" },
  db_reference: { icon: Database, tone: "amber", label: "Database use" },
};

const CodeInsight = () => {
  const [kind, setKind] = useState("all");
  const [search, setSearch] = useState("");
  const { data, isLoading, error } = useQuery({
    queryKey: ["code-insight"],
    queryFn: () => graphqlRequest(codeQuery),
    staleTime: 30000,
  });
  const rows = data?.data?.rows || [];
  const visible = useMemo(() => {
    const term = search.trim().toLowerCase();
    return rows.filter((row) => {
      if (kind !== "all" && row.kind !== kind) {
        return false;
      }
      if (!term) {
        return true;
      }
      return [row.name, row.title, row.summary, row.path, row.qualified_name, row.signature, row.db_object_id]
        .filter(Boolean)
        .some((value) => String(value).toLowerCase().includes(term));
    });
  }, [rows, kind, search]);
  // Without a code source there is nothing to search, so the search bar goes.
  const noSource = Boolean(error) && /table not found/i.test(errorText(error, ""));
  const kindOptions = kinds.map((value) => ({
    value,
    label: value === "all" ? "All" : kindLooks[value].label,
    count: value === "all" ? rows.length : rows.filter((row) => row.kind === value).length,
  }));

  return (
    <div className="grid max-w-6xl gap-6">
      <PageHeader
        title="Code"
      />

      {!noSource && !isLoading && (
        <div className="grid gap-3">
          <SearchField aria-label="Search code" value={search} onChange={(event) => setSearch(event.target.value)} placeholder="Search files and symbols" />
          <FilterChips label="Code row kind" value={kind} options={kindOptions} onChange={setKind} />
        </div>
      )}

      <Panel>
        {isLoading ? (
          <LoadingState />
        ) : noSource ? (
          <EmptyState title="No code source" message="Add a code source (kind: code) to the config, and DeepORG indexes its files, symbols and the database tables they use." />
        ) : error ? (
          <DataErrorState
            error={error}
            permissionMessage="Your role needs code read access, and a code source must be configured."
            unavailableMessage="Couldn't load code."
          />
        ) : visible.length ? (
          <div className="-mx-3 grid grid-cols-[minmax(0,1fr)] gap-0.5">
            <p className="hud-label px-3 pb-2">{visible.length} of {rows.length}</p>
            {visible.map((row) => (
              <CodeRow key={row.id} row={row} />
            ))}
          </div>
        ) : (
          <EmptyState title="No matches" />
        )}
      </Panel>
    </div>
  );
};

const CodeRow = ({ row }) => {
  const details = parseJSON(row.details_json, {});
  const title = row.title || row.name || row.path || row.id;
  const location = row.path ? `${row.path}${row.start_row ? `:${row.start_row}` : ""}` : row.db_object_id;
  const look = kindLooks[row.kind] || kindLooks.file;
  const Icon = look.icon;
  return (
    <article data-tone={look.tone} className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 rounded-xl px-3 py-3 transition-colors hover:bg-accent">
      <span aria-hidden="true" title={look.label} className="tone-dot size-8"><Icon className="size-4" strokeWidth={1.75} /></span>
      <div className="min-w-0">
        <div className="flex min-h-8 flex-wrap items-center gap-x-2">
          <h3 className="min-w-0 truncate text-sm font-medium text-heading">{title}</h3>
          <span className="font-mono text-[0.6875rem] text-[var(--tone)]">{look.label.toLowerCase()}</span>
        </div>
        {row.summary && <p className="text-sm leading-6 text-muted-foreground">{row.summary}</p>}
        {row.signature && (
          <pre className="mt-2 max-w-full overflow-auto rounded-xl bg-card p-3 font-mono text-xs leading-5 shadow-[inset_0_0_0_1px_var(--border)]">
            <code>{row.signature}</code>
          </pre>
        )}
        <p className="mt-1.5 font-mono text-[0.6875rem] text-muted-foreground">
          {[location, row.language, row.symbol_kind, row.database_name && [row.database_name, row.table_name, row.column_name].filter(Boolean).join("."), details?.kind].filter(Boolean).join(" · ")}
        </p>
      </div>
    </article>
  );
};


export default CodeInsight;
