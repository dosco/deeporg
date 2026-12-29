import React, { useState } from "react";
import { Textarea } from "@/components/ui/textarea";
import { Input } from "@/components/ui/input";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Link } from "@/app/router";
import { Button } from "../components/ui/button";
import { graphqlRequest, parseJSON } from "../services/graphql";
import { operatorIdentityKey, useOperatorIdentity } from "../services/identity";

const definitionQuery = `query WorkflowDefinition($name:String!) {
  gj_workflow(where:{name:{eq:$name}},limit:1){name code source_hash}
}`;
const startMutation = `mutation StartCheckpoint($input:JSON!) {
  gj_workflow_execution(insert:$input){id status result_json error}
}`;

const newKey = () => "web-" + Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2, "0")).join("");

export function WorkflowLauncher({ name }) {
  const identity = operatorIdentityKey(useOperatorIdentity());
  const { data } = useQuery({
    queryKey: ["workflow-definition", identity, name], retry: false, gcTime: 0,
    queryFn: async () => {
      const response = await graphqlRequest(definitionQuery, { name });
      const rows = response.data?.gj_workflow;
      const row = Array.isArray(rows) ? rows[0] : rows;
      if (row?.name !== name || !row.source_hash) return null;
      const header = row.code?.trim().split("\n", 1)[0].trim();
      if (header === "// @deeporg-resume") return { resume: true };
      const marker = "// @deeporg-checkpoint ";
      if (!header?.startsWith(marker)) return null;
      const spec = parseJSON(header.slice(marker.length));
      if (typeof spec?.question !== "string" || typeof spec?.route !== "string" || typeof spec?.next !== "string" ||
        !Array.isArray(spec.options) || !spec.options.every((option) => typeof option === "string")) return null;
      return { ...spec, hash: row.source_hash };
    },
  });
  if (!data) return null;
  if (data.resume) return <p className="mt-4 text-sm">This step runs only after a team answers a workflow question.</p>;
  return <StartCheckpoint key={identity + data.hash} name={name} spec={data} />;
}

function StartCheckpoint({ name, spec }) {
  const client = useQueryClient();
  const [variables, setVariables] = useState("{}");
  const [task, setTask] = useState("");
  const [key, setKey] = useState(newKey);
  const input = parseJSON(variables);
  const valid = input && typeof input === "object" && !Array.isArray(input);
  const start = useMutation({
    retry: false, gcTime: 0,
    mutationFn: async () => {
      const response = await graphqlRequest(startMutation, { input: {
        workflow_name: name, checkpoint_key: key.trim(), expected_source_hash: spec.hash, variables: input,
        ...(task.trim() && { task_id: task.trim() }),
      } });
      const result = response.data?.gj_workflow_execution;
      const row = Array.isArray(result) ? result[0] : result;
      const receipt = parseJSON(row?.result_json);
      if (row?.error || !receipt?.thread_id) throw new Error(row?.error || "Couldn’t confirm this run. Retry with the same key.");
      return receipt;
    },
    onSuccess: () => {
      client.invalidateQueries({ queryKey: ["reviews"] });
      client.invalidateQueries({ queryKey: ["notifications"] });
      client.invalidateQueries({ queryKey: ["mission"] });
    },
  });
  return <section className="mt-6 grid min-w-0 gap-3 rounded-xl border border-border p-4 text-sm" aria-label="Human review">
    <h3 className="font-medium text-heading">Review with {spec.route}</h3>
    <p>{spec.question}</p>
    <ul className="list-disc pl-5 text-muted-foreground">{spec.options.map((option) => <li key={option}>{option}</li>)}</ul>
    <p className="text-xs leading-5 text-muted-foreground">This starts a private draft. You decide when to send it. After the team answers, <strong>{spec.next}</strong> uses the saved result to finish in chat.</p>
    {start.data ? <>
      <p role="status">Workflow status · {start.data.status}</p>
      <p className="break-all text-xs text-muted-foreground">Run key · {key.trim()}</p>
      <Link className="underline" to={"/user/agent?thread=" + encodeURIComponent(start.data.thread_id)}>Open workflow in chat</Link>
      <Link className="underline" to="/user/inbox">Review in Inbox</Link>
      <Button variant="secondary" onClick={() => { setKey(newKey()); start.reset(); }}>Prepare another run</Button>
    </> : <form className="grid gap-3" onSubmit={(event) => {
      event.preventDefault();
      if (valid && key.trim() && !start.isPending) start.mutate();
    }}>
      <label>Variables (JSON object)
        <Textarea className="mt-1 font-mono text-xs" rows={5} disabled={start.isPending} value={variables} onChange={(event) => setVariables(event.target.value)} />
      </label>
      {!valid && <p role="alert">Enter a JSON object.</p>}
      <label>Task ID (optional)<Input className="mt-1 font-mono text-xs" disabled={start.isPending} value={task} onChange={(event) => setTask(event.target.value)} /></label>
      <label>Run key<Input className="mt-1 font-mono text-xs" disabled={start.isPending} maxLength={160} required value={key} onChange={(event) => setKey(event.target.value)} /></label>
      <p className="text-xs text-muted-foreground">Keep this key for retries. A new key starts separate work.</p>
      {start.error && <p role="alert" className="text-destructive">{start.error.message}</p>}
      <Button disabled={!valid || !key.trim() || start.isPending} type="submit">{start.isPending ? "Starting…" : "Create private draft"}</Button>
    </form>}
  </section>;
}
