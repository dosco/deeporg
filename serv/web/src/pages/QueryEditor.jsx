import React, { useEffect, useRef, useState } from "react";
import { Select } from "@/components/ui/select";
import { AlignLeft, Braces, ChevronDown, ChevronUp, ListFilter, Play, Square } from "@/components/icons";
import { PageHeader } from "../components/ui";
import { Button } from "@/components/ui/button";
import { CopyButton } from "@/components/ui/copy-button";
import CodeEditor from "@/components/graphql/CodeEditor";
import JsonResponse from "@/components/graphql/JsonResponse";
import { operatorIdentityKey, useOperatorIdentity } from "@/services/identity";
import { runOperation } from "@/services/workbench";
import { cn } from "@/lib/utils";

const defaultQuery = `query SourceHealth {
  gj_runtime(
    where: { kind: { eq: "source" } }
    order_by: { source: asc }
  ) {
    source
    source_kind
    status
    severity
    summary
    next_action
  }
}
`;

function parseObject(label, text) {
  let value;
  try {
    value = JSON.parse(text.trim() || "{}");
  } catch (error) {
    throw new Error(`${label} must be valid JSON. ${error.message}`);
  }
  if (!value || typeof value !== "object" || Array.isArray(value)) throw new Error(`${label} must be a JSON object.`);
  return value;
}

export default function QueryEditor() {
  const operator = useOperatorIdentity();
  return <Workbench key={operatorIdentityKey(operator)} account={operator.accountId} />;
}

const panel = "grid min-h-0 min-w-0 overflow-hidden soft-card";
const bar = "flex min-h-12 min-w-0 flex-wrap items-center gap-1 border-b border-border px-1 text-sm sm:px-3";

function Workbench({ account }) {
  const editor = useRef(null);
  const active = useRef(null);
  const [query, setQuery] = useState(defaultQuery);
  const [variables, setVariables] = useState("");
  const [headers, setHeaders] = useState("");
  const [drawer, setDrawer] = useState("");
  const [recent, setRecent] = useState([]);
  const [result, setResult] = useState("");
  const [running, setRunning] = useState(false);
  const [status, setStatus] = useState("");
  const [error, setError] = useState(false);

  useEffect(() => () => active.current?.abort(), []);

  function stop() {
    active.current?.abort();
    active.current = null;
    setRunning(false);
    setStatus("Stopped");
  }

  async function run() {
    if (active.current || !query.trim()) return;
    const controller = new AbortController();
    active.current = controller;
    const start = performance.now();
    const elapsed = () => Math.round(performance.now() - start) + " ms";
    setRunning(true);
    setError(false);
    setStatus("Running…");
    setResult("");
    try {
      const params = { query, variables: parseObject("Variables", variables) };
      const requestHeaders = parseObject("Headers", headers);
      const title = query.trim().replace(/\s+/g, " ").slice(0, 65);
      setRecent((previous) => [{ query, variables, title }, ...previous.filter((entry) => entry.query !== query)].slice(0, 15));
      let received = false;
      await runOperation(account, params, {
        signal: controller.signal, headers: requestHeaders,
        onResult(payload) {
          received = true;
          setError(Boolean(payload?.errors?.length));
          setResult(JSON.stringify(payload, null, 2));
          setStatus(elapsed());
        },
      });
      if (!controller.signal.aborted && !received) setStatus("Stream closed");
    } catch (err) {
      if (controller.signal.aborted) return;
      setStatus(elapsed());
      setResult(JSON.stringify({ errors: [{ message: err.message }] }, null, 2));
      setError(true);
    } finally {
      if (active.current === controller) {
        active.current = null;
        setRunning(false);
      }
    }
  }

  function shortcut(event) {
    if ((event.metaKey || event.ctrlKey) && event.key === "Enter" && !event.nativeEvent.isComposing) {
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) void run();
    }
  }

  return (
    <div onKeyDownCapture={shortcut} className="grid grid-cols-1 h-[calc(100dvh-var(--chrome-top)-var(--chrome-bottom))] min-h-[40rem] grid-rows-[auto_minmax(0,1fr)] gap-(--gutter) p-(--gutter) md:min-h-[32rem]">
      <PageHeader title="Workbench" actions={
        <>
          <Select aria-label="Recent operations" value="" disabled={!recent.length || running}
            className="w-40"
            onChange={(event) => {
              const entry = recent[Number(event.target.value)];
              setQuery(entry.query);
              setVariables(entry.variables);
              setResult("");
              setStatus("");
              setError(false);
            }}>
            <option value="" disabled>Recent queries</option>
            {recent.map((item, index) => <option key={index} value={index}>{item.title}</option>)}
          </Select>
          {running ? (
            <Button onClick={stop} variant="destructive"><Square fill="currentColor" />Stop</Button>
          ) : (
            <Button onClick={run} disabled={!query.trim()} title="Run (Ctrl or ⌘ + Enter)"><Play fill="currentColor" />Run
              <kbd className="hidden font-mono text-xs opacity-70 sm:inline">⌘ / Ctrl ↵</kbd>
            </Button>
          )}
        </>
      } />
      <div className="grid min-h-0 grid-cols-1 grid-rows-[3fr_2fr] gap-4 lg:grid-cols-2 lg:grid-rows-1">
        <section aria-label="Request" className={cn(panel, "grid-rows-[auto_minmax(0,1fr)_auto]")}>
          <div className={bar}>
            <h2 className="mr-auto pl-1 font-medium">Query</h2>
            <Button variant="ghost" size="sm" className="px-1 sm:px-3" title="Suggestions (Ctrl+Space)" onClick={() => editor.current.suggest()}><ListFilter />Suggest</Button>
            <Button variant="ghost" size="sm" className="px-1 sm:px-3" onClick={() => editor.current.indent()}><AlignLeft />Indent</Button>
            <CopyButton label="Copy query" text={query} />
          </div>
          <CodeEditor ref={editor} label="GraphQL query" account={account} value={query} onChange={setQuery} hint="Start typing a query or press Ctrl+Space" />
          <div className="border-t border-border">
            <div className="flex h-11 items-center px-2">
              {["Variables", "Headers"].map((name) => (
                <Button key={name} variant="ghost" size="sm" aria-expanded={drawer === name}
                  className={drawer === name ? "text-brand" : "text-muted-foreground"}
                  onClick={() => setDrawer(drawer === name ? "" : name)}>
                  {name}{(name === "Variables" ? variables : headers).trim() && <span className="size-1.5 rounded-full bg-brand" />}
                  {drawer === name ? <ChevronDown /> : <ChevronUp />}
                </Button>
              ))}
              <span className="ml-auto hidden pr-2 text-xs text-muted-foreground xl:inline">Ctrl+Space for suggestions</span>
            </div>
            {drawer && <div className="h-24 bg-raised md:h-[clamp(6rem,18vh,14rem)]">
              <CodeEditor key={drawer} mode="json" label={drawer + " JSON"} value={drawer === "Variables" ? variables : headers}
                onChange={drawer === "Variables" ? setVariables : setHeaders} hint={drawer === "Variables" ? '{ "limit": 10 }' : '{ "X-Request-ID": "example" }'} />
            </div>}
          </div>
        </section>
        <section aria-label="Response" className={cn(panel, "grid-rows-[auto_minmax(0,1fr)]")}>
          <div className={bar}>
            <h2 className="mr-auto pl-1 font-medium">Response</h2>
            <span role="status" className={cn("mr-2 font-mono text-xs", error ? "text-destructive" : "text-muted-foreground")}>
              {error ? "Error · " : running && result ? "Streaming · " : ""}{status}
            </span>
            {result && <CopyButton label="Copy response" text={result} />}
          </div>
          {result ? <JsonResponse value={result} /> : (
            <div className="grid place-content-center justify-items-center gap-3 text-center text-sm text-muted-foreground">
              <Braces className="size-7 opacity-60" strokeWidth={1.4} />
              {running ? "Waiting for a response…" : "Run a query to see the response here."}
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
