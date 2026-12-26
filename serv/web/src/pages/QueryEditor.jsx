import "../setupGraphiQLWorkers";
import React, { useEffect, useMemo } from "react";
import { GraphiQL } from "graphiql";

import { PageHeader } from "../components/ui";
import { useTheme } from "@/components/theme-provider";
import { useConsole } from "@/components/Layout/console-context";
import { workbenchFetcher } from "@/services/workbench";
import "graphiql/style.css";

const defaultQuery = `query SourceHealth {
  gj_runtime(where: { kind: { eq: "source" } }, order_by: { source: asc }) {
    source
    source_kind
    status
    severity
    summary
    next_action
  }
}
`;

const QueryEditor = () => {
  const { resolvedTheme } = useTheme();
  const { bootstrap } = useConsole();
  const account = bootstrap?.account?.id;
  const fetcher = useMemo(() => workbenchFetcher(account), [account]);
  useEffect(() => () => fetcher.stop(), [fetcher]);

  return (
    <div className="grid h-[calc(100dvh-var(--chrome-top)-var(--chrome-bottom))] min-h-[38rem] grid-rows-[auto_minmax(0,1fr)] overflow-hidden">
      <div className="px-4 py-4 sm:px-6">
        <PageHeader title="Workbench" />
      </div>
      <div className="graphiql-shell min-h-0">
        <GraphiQL key={account} fetcher={fetcher} forcedTheme={resolvedTheme} initialQuery={defaultQuery} />
      </div>
    </div>
  );
};

export default QueryEditor;
