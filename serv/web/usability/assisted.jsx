import React from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { Button } from "@/components/ui/button";
import { Select } from "@/components/ui/select";
import AccessPlanner from "@/components/Layout/AccessPlanner";
import { tasks } from "./tasks.mjs";
import "@/index.css";

// Simulate only the account endpoints for the displayed examples. A different
// sentence must never produce an unrelated approval, even in the offline demo.
const examples = [
  { name: "Give one view of a report", question: tasks.find(t => t.title === "Give temporary access").text },
  { name: "Move a teammate", question: tasks.find(t => t.title === "Move").text },
  { name: "Check for unused access", question: "Can I be certain Casey never changed data in ops in the last 90 days?" },
  { name: "Ask for a temporary edit", question: "Let Casey edit just ticket 42 for an hour. Can we do that?" },
];

function preview(n) {
  if (n === 2) return { answer: "No. We saw a read on ops, but we’re missing part of the last 90 days. Casey might have made changes during that gap. Ask Casey before removing access." };
  if (n === 3) return { answer: "We can’t grant temporary editing rights. Changing the Support profile would affect everyone on it and would have no end date. If you know the exact change, you can ask to review that one update instead." };
  const expiry = new Date(Date.now() + 3600000).toISOString().replace(/\.\d+Z$/, "Z");
  const review = n === 0 ? {
    title: "Review Ticket status",
    draft: { kind: "temporary", report: "sample", person: "casey@example.test", expires_at: expiry, limit: 1 },
    effects: [
      { label: "Recipient", text: "casey@example.test (membership 42)" },
      { label: "Scope", text: "ops / tickets / 42. Fields: status." },
      { label: "Limits", text: "One use before " + expiry + "." },
      { label: "Access added", text: "Read only. This grants access to this report alone. The recipient’s profile stays the same." },
      { label: "Purpose", text: "Check ticket status once." },
    ],
  } : {
    title: "Review access profile",
    draft: { kind: "profile", profile: "Finance", team: "Escalations", remove_right: "review", person: "casey@example.test" },
    effects: [
      { label: "Team right removed", text: "casey@example.test stays on Escalations and loses the right to review." },
      { label: "Profile assignment", text: "Assign Finance to casey@example.test." },
      { label: "People affected", text: "One current account member." },
      { label: "Standing change", text: "This assignment has no end date." },
      { label: "Source eligibility added", text: "billing" },
      { label: "Source eligibility removed", text: "ops" },
      { label: "Work that stops", text: "1 bounded task, 0 temporary grants and 0 report definitions." },
      { label: "Coverage", text: "This checks account policy, invitations and bounded grants. Other schedules, bot audiences, saved queries and disclosure paths need separate checks." },
      { label: "Purpose", text: "Transfer to Finance." },
    ],
  };
  review.effects.push({ label: "Approver", text: "You can approve this change." });
  return { permission_reviews: [{ ...review, review: "sample-" + n, can_decide: true }] };
}

function exampleAPI(n) {
  let review, pending;
  return async (url, options = {}) => {
    const path = url.replace(/^\/api\/v1\/accounts\/17\//, "");
    const body = JSON.parse(options.body || "{}");
    if (path === "agent" && options.method === "POST" && body.permissions_only === true) {
      review = pending = null;
      if (body.instruction !== examples[n].question) {
        return Response.json({ answer: "This offline example has a fixed reply. Choose Reset example to restore the sample request." });
      }
      const result = preview(n);
      review = result.permission_reviews?.[0];
      return Response.json(result);
    }
    if (path === "access/requests" && options.method === "POST" && review && !pending &&
        body.review === review.review && JSON.stringify(body.draft) === JSON.stringify(review.draft)) {
      pending = { id: "apr_access_sample", hash: "sample", status: "pending", summary: { text: review.title },
        preview: { kind: "permissions", effects: review.effects, shared_profile: false } };
      return Response.json({ id: pending.id });
    }
    if (pending && path === "agent/approvals/" + pending.id) {
      if (!options.method || options.method === "GET") return Response.json(pending);
      if (options.method === "POST" && pending.status === "pending" && body.decision === "approve" && body.hash === pending.hash) {
        pending.status = "executed";
        return Response.json(pending);
      }
    }
    return Response.json({ error: "Request outside this example." }, { status: 400 });
  };
}

function Example() {
  const [sample, setSample] = React.useState(0);
  const [attempt, reset] = React.useReducer(value => value + 1, 0);
  const [client] = React.useState(() => new QueryClient());
  React.useLayoutEffect(() => { window.fetch = exampleAPI(sample); }, [sample, attempt]);
  return <main className="mx-auto grid max-w-xl gap-4 p-4 sm:py-10">
    <header className="grid gap-2">
      <p className="text-sm text-muted-foreground">DeepORG · Offline example</p>
      <h1 className="text-xl font-semibold">Ask about access</h1>
      <p className="text-sm">The request is already filled in. See what would change before you decide. These replies are simulated and no real access changes.</p>
    </header>
    <label className="grid gap-1 text-sm font-medium">Example
      <Select value={sample} onChange={e => setSample(Number(e.target.value))}>
        {examples.map(({name}, i) => <option value={i} key={name}>{name}</option>)}
      </Select>
    </label>
    <QueryClientProvider client={client}>
      <AccessPlanner account="17" admin key={sample + "-" + attempt} initialRequest={examples[sample].question} />
    </QueryClientProvider>
    <Button variant="quiet" size="sm" className="justify-self-start" onClick={reset}>Reset example</Button>
  </main>;
}
createRoot(document.getElementById("root")).render(<Example />);
