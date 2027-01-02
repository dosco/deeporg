import React from "react";
import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { useLocation } from "@/app/router";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { ConsoleProvider } from "@/components/Layout/console-context";
import { MemoryRouter } from "@/test/MemoryRouter";
import Inbox from "./Inbox";
import Pulse from "./Pulse";

const date = "2027-01-04T17:00:00Z";
const lead = { id: "approval_1", kind: "scheduled_approval", why: "owner", expires_at: date };
const snapshot = {
  as_of: date, refresh_ms: 30_000, reviews_available: true, partial: false,
  progress: { verified: 12, unchecked: 3, from: date, zone: "UTC" },
};
const bootstrap = { identity: { user_ref: "person", role: "user" }, account: { id: "55" }, scope: { access_revision: "1" } };
const clients = [];

function Pages() {
  return useLocation().pathname === "/user/inbox" ? <Inbox /> : <Pulse />;
}

function mount(load, path = "/user/pulse", identity = bootstrap) {
  vi.stubGlobal("fetch", vi.fn(load));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  clients.push(client);
  render(<QueryClientProvider client={client}>
    <ConsoleProvider value={{ bootstrap: identity }}>
      <MemoryRouter initialEntries={[path]}><Pages /></MemoryRouter>
    </ConsoleProvider>
  </QueryClientProvider>);
  return client;
}

afterEach(() => {
  cleanup();
  clients.splice(0).forEach(client => client.clear());
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it("puts the lead before progress and explains why it needs you on demand", async () => {
  mount(url => {
    expect(url).toBe("/api/v1/accounts/55/console/pulse");
    return Response.json({ ...snapshot, lead, more: 2, more_urgent: 1 });
  });
  const user = userEvent.setup();
  const card = await screen.findByRole("region", { name: "A scheduled change needs your approval" });
  expect(screen.getAllByRole("region")[0]).toBe(card);
  expect(within(card).getByText("Needs your attention")).toBeVisible();
  expect(screen.getByText("12")).toBeVisible();
  expect(screen.getByText("3 closed without verification")).toBeVisible();
  expect(within(card).getByText("Review expires")).toBeVisible();
  expect(screen.queryByText("Needs attention now")).toBeNull();
  expect(screen.getByRole("link", { name: /View decisions.*1 more urgent.*2 other/ })).toBeVisible();
  await user.click(within(card).getByText("Why me?"));
  expect(within(card).getByText(/work you own/)).toBeVisible();
});

it("keeps partial coverage distinct from a quiet day", async () => {
  mount(() => Response.json({ ...snapshot, partial: true }));
  expect(await screen.findByText(/couldn’t check every review/)).toBeVisible();
  expect(screen.queryByText(/No tracked reviews/)).toBeNull();
  expect(screen.getByRole("link", { name: "Open Inbox" })).toBeVisible();
});

it("shows a quiet day without inventing a decision", async () => {
  mount(() => Response.json(snapshot));
  expect(await screen.findByText(/No tracked reviews are waiting/)).toBeVisible();
  expect(screen.queryByRole("link", { name: "Review in Inbox" })).toBeNull();
  expect(screen.queryByText("Needs your attention")).toBeNull();
});

it("opens the exact review, submits its version and refreshes the brief", async () => {
  let open = true;
  mount(async (url, options) => {
    if (url === "/api/v1/accounts/55/graphql") {
      const payload = JSON.parse(options.body);
      expect(payload.variables.id).toBe(lead.id);
      expect(payload.variables.input).toMatchObject({ action: "approve", expected_version: "current" });
      open = false;
      return Response.json({ data: { gj_review: { id: lead.id, status: "completed", detail: { status: "executed" } } } });
    }
    if (url.endsWith("?review=approval_1")) {
      return Response.json(open ? { ...snapshot, review: {
        id: lead.id, version: "current", kind: "write", status: "pending", direction: "incoming",
        title: "Hold dispatch record 7001", detail: { id: "1", hash: "current", status: "pending", preview: { available: true, rows: 1 } },
        actions: ["approve", "reject"],
      } } : snapshot);
    }
    expect(url).toBe("/api/v1/accounts/55/console/pulse");
    return Response.json(open ? { ...snapshot, lead } : snapshot);
  });
  const user = userEvent.setup();
  await user.click(await screen.findByRole("link", { name: "Review in Inbox" }));
  expect(await screen.findByText("Hold dispatch record 7001")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Approve", exact: true }));
  expect(await screen.findByText(/no longer waiting for you/)).toBeVisible();
  await user.click(screen.getByRole("link", { name: "Back to Pulse" }));
  expect(await screen.findByText(/No tracked reviews are waiting/)).toBeVisible();
});

it("never reads the focus with a different selected account", async () => {
  mount(() => { throw new Error("Unexpected fetch"); }, "/user/inbox?review=approval_1&review-account=12&from=pulse");
  expect(await screen.findByText(/no longer waiting for you in this account/)).toBeVisible();
  expect(fetch).not.toHaveBeenCalled();
});

it("pages the ranked decisions and keeps the Pulse return path", async () => {
  mount(url => Response.json(url.includes("after=")
    ? { ...snapshot, items: [{ ...lead, id: "approval_2", kind: "answer" }], cursor_changed: true }
    : url.includes("view=queue") ? { ...snapshot, items: [lead], next: "page.15" }
      : { ...snapshot, lead, more: 1 }));
  const user = userEvent.setup();
  await user.click(await screen.findByRole("link", { name: /View decisions/ }));
  await user.click(await screen.findByRole("button", { name: "Next page" }));
  expect(await screen.findByText("A question needs an answer")).toBeVisible();
  expect(screen.getByText(/queue changed/)).toBeVisible();
  expect(screen.getByRole("link", { name: "Review" })).toHaveAttribute("href", expect.stringContaining("from=pulse-queue"));
});

it("keeps known decisions reachable even if the full count is unavailable", async () => {
  mount(url => Response.json(url.includes("view=queue")
    ? { ...snapshot, partial: true, items: [lead, { ...lead, id: "approval_2", kind: "check_commit", urgent: true }] }
    : { ...snapshot, partial: true, lead }));
  const user = userEvent.setup();
  await user.click(await screen.findByRole("link", { name: "View decisions" }));
  expect(await screen.findByText("Needs attention now")).toBeVisible();
  expect(screen.getByText(/couldn’t check every review/)).toBeVisible();
});

it("returns to the same queue page after inspecting an unchanged review", async () => {
  mount(url => Response.json(url.includes("review=") ? snapshot : { ...snapshot, items: [lead] }), "/user/pulse?view=queue&after=page.15");
  const user = userEvent.setup();
  await user.click(await screen.findByRole("link", { name: "Review" }));
  await user.click(await screen.findByRole("link", { name: "Back to Pulse" }));
  await screen.findByRole("link", { name: "Review" });
  expect(fetch.mock.calls.at(-1)[0]).toBe("/api/v1/accounts/55/console/pulse?view=queue&after=page.15");
});

const focusPath = "/user/inbox?review=approval_1&review-account=55&from=pulse";
function approvalReview(status = "pending") {
  return {
    id: lead.id, version: "same-hash", kind: "write", status: "pending", direction: "incoming",
    title: "Hold dispatch record", actions: status === "pending" ? ["approve", "reject"] : ["check_commit"],
    detail: { id: "1", hash: "same-hash", status, preview: { available: true, rows: 1 },
      result: status === "approved" ? { canCheckCommit: true } : null },
  };
}

it("removes the old approval form when another tab claims the same hash for a receipt check", async () => {
  let review = approvalReview();
  const client = mount(() => Response.json({ ...snapshot, review }), focusPath);
  expect(await screen.findByRole("button", { name: "Approve" })).toBeVisible();
  review = approvalReview("approved");
  await act(async () => client.invalidateQueries({ queryKey: ["pulse"] }));
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
  expect(screen.getByRole("button", { name: /Check if the change committed/ })).toBeVisible();
});

it("removes expired confirmation controls while the replacement read is still in flight", async () => {
  vi.useFakeTimers();
  let calls = 0;
  mount(() => ++calls > 1 ? new Promise(() => {}) : Response.json({
    ...snapshot, review: approvalReview(), review_expires_at: "2027-01-04T17:00:01Z", refresh_ms: 1000,
  }), focusPath);
  await act(async () => vi.advanceTimersByTimeAsync(10));
  expect(screen.getByRole("button", { name: "Approve" })).toBeVisible();
  await act(async () => vi.advanceTimersByTimeAsync(1000));
  expect(calls).toBe(2);
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
});

it("drops private details immediately when refreshed access is denied", async () => {
  let allowed = true;
  const client = mount(() => allowed ? Response.json({ ...snapshot, review: approvalReview() }) : Response.json({}, { status: 403 }), focusPath);
  expect(await screen.findByText("Hold dispatch record")).toBeVisible();
  allowed = false;
  await act(async () => client.invalidateQueries({ queryKey: ["pulse"] }));
  expect(screen.queryByText("Hold dispatch record")).toBeNull();
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
});

it("waits for an explicit choice before continuing work from a focused question", async () => {
  const ready = {
    id: "question_1", version: "ready-version", direction: "outgoing", kind: "question", status: "ready",
    actions: ["continue", "cancel"], detail: { question: "Which orders?", answer: "Pending orders" },
  };
  let writes = 0;
  mount((url, options) => {
    if (url.endsWith("/graphql")) {
      writes++;
      expect(JSON.parse(options.body).variables.input).toMatchObject({ action: "continue", expected_version: "ready-version" });
      return Response.json({ data: { gj_review: { id: ready.id, status: "completed" } } });
    }
    return Response.json(writes ? snapshot : { ...snapshot, review: ready });
  }, "/user/inbox?review=question_1&review-account=55&from=pulse");
  const user = userEvent.setup();
  const button = await screen.findByRole("button", { name: "Continue in chat" });
  expect(writes).toBe(0);
  await user.click(button);
  expect(await screen.findByText(/no longer waiting/)).toBeVisible();
  expect(writes).toBe(1);
});

it("distinguishes unchecked work, an empty week, and a failed progress check", async () => {
  let data = { ...snapshot, progress: { ...snapshot.progress, verified: 0 }, reviews_available: false };
  const client = mount(() => Response.json(data));
  expect(await screen.findByText("3 tasks closed without verification")).toBeVisible();
  expect(screen.queryByText(/No tracked reviews/)).toBeNull();
  data = { ...data, progress: { ...data.progress, unchecked: 0 } };
  await act(async () => client.invalidateQueries({ queryKey: ["pulse"] }));
  expect(screen.getByText("No tasks closed this week.")).toBeVisible();
  data = { ...data, progress: null, progress_unavailable: true };
  await act(async () => client.invalidateQueries({ queryKey: ["pulse"] }));
  expect(screen.getByText(/couldn’t be checked/)).toBeVisible();
  expect(screen.queryByText("No tasks closed this week.")).toBeNull();
});

const result = {
  id: "approval_1", title: "Open balance", state: "miss", decision: "approved", execution: "executed", at: date,
  outcome: "miss", checked: date, can_investigate: true,
  measures: [{ name: "Open balance", unit: "cents", comparison: "at most", target: "300000", before: "520000", projected: "290000", actual: "310000" }],
};
const sections = ["decisions", "tasks", "cases"];
const explore = { sections, as_of: date, explore: { section: "decisions", records: [
  { id: result.id, title: result.title, state: "miss", at: date }, { id: "approval_2", state: "hit" },
  { id: "approval_3", state: "error" }, { id: "approval_4", state: "pending" },
] } };

it("only reads result evidence on demand and keeps current data separate from the recorded measure", async () => {
  mount((url, options) => {
    expect(options.method || "GET").toBe("GET");
    if (url.endsWith("&investigate=1")) return Response.json({ as_of: date, result: { ...result,
      investigation: { total: "9007199254740993", rows: 8, gap: "9007199254440993", contributors: [{ id: "17", value: "320" }] } } });
    if (url.endsWith("&result=approval_1")) return Response.json({ as_of: date, result });
    if (url.endsWith("?view=explore")) return Response.json(explore);
    return Response.json({ ...snapshot, sections });
  });
  const user = userEvent.setup();
  await user.click(await screen.findByRole("link", { name: "Explore results" }));
  expect(await screen.findByText(/1 of 2 measured changes met their targets/)).toBeVisible();
  expect(screen.getByText("Check failed")).toBeVisible();
  await user.click(screen.getByRole("link", { name: /Open balance/ }));
  expect(await screen.findByText("Change applied")).toBeVisible();
  expect(screen.getByText("290,000")).toBeVisible();
  expect(screen.getByText("310,000")).toBeVisible();
  expect(fetch).toHaveBeenCalledTimes(3);
  await user.click(screen.getByRole("button", { name: "Investigate privately" }));
  expect(await screen.findByText(/9,007,199,254,740,993/)).toBeVisible();
  expect(screen.getByText("Record 17")).toBeVisible();
  expect(screen.getByText("310,000")).toBeVisible();
  await user.click(screen.getByRole("button", { name: "Hide breakdown" }));
  expect(screen.queryByText("Record 17")).toBeNull();
  await user.click(screen.getByRole("link", { name: "Back to results" }));
  expect(await screen.findByText("Open balance")).toBeVisible();
});

it("shows the settled result in Inbox, with the existing follow-up and exact recovery review", async () => {
  mount(() => Response.json({ ...snapshot, result: { ...result, review_id: "approval_fix", thread: "th_97" } }), focusPath);
  expect(await screen.findByRole("link", { name: "Review recovery" })).toHaveAttribute("href", expect.stringContaining("review=approval_fix&from=pulse&review-account=55"));
  expect(screen.getByRole("link", { name: "Open follow-up" })).toHaveAttribute("href", "/user/agent?thread=th_97");
  expect(screen.getByRole("link", { name: "Follow in Pulse" })).toHaveAttribute("href", expect.stringContaining("result=approval_1&account=55"));
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
  expect(fetch).toHaveBeenCalledOnce();
});

it("separates verified steps from task closure and scheduled recovery", async () => {
  const open = { id: result.id, decision: "approved", execution: "executed", state: "monitoring", verified: true, steps: 2,
    task: { id: "task:91", title: "Check batch capacity", state: "open" },
    case: { state: "monitoring", checks: 1, required: 2, due: date } };
  const client = mount(() => Response.json({ ...snapshot, result: open }), focusPath);
  expect(await screen.findByText("1 of 2 recovery checks passed")).toBeVisible();
  expect(screen.getByText(/Requested state verified/)).toBeVisible();
  expect(screen.getByRole("heading", { name: "Task open" })).toBeVisible();
  expect(screen.getByRole("link", { name: "Check batch capacity" })).toHaveAttribute("href", "/user/tasks?task_id=task%3A91");
  expect(screen.queryByText(/Recovery confirmed/)).toBeNull();
  open.state = "recovered";
  open.case = { state: "recovered", at: date };
  await act(async () => client.invalidateQueries({ queryKey: ["pulse"] }));
  expect(screen.getByText(/monitor confirmed recovery/)).toBeVisible();
  expect(screen.queryByText(/1 of 2 recovery/)).toBeNull();
});

it.each([
  [{ execution: "partial", steps: 1 }, "Earlier steps took effect"],
  [{ execution: "executed", outcome: "error" }, "Whether the target was met is unknown"],
  [{ decision: "rejected" }, "The original issue may still be open"],
])("explains incomplete evidence for %j without claiming success", async (change, message) => {
  mount(() => Response.json({ ...snapshot, result: { id: lead.id, state: change.outcome || change.execution || change.decision, decision: "approved", ...change } }), focusPath);
  expect(await screen.findByText(new RegExp(message))).toBeVisible();
  expect(screen.queryByText(/Target met|Target missed/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
});

it("blocks a saved result from another account without fetching it", async () => {
  mount(() => { throw new Error("Unexpected fetch"); }, "/user/pulse?view=explore&result=approval_1&account=12");
  expect(await screen.findByText(/result is unavailable/)).toBeVisible();
  expect(fetch).not.toHaveBeenCalled();
});

it("preserves the selected page and never labels a limited list as complete", async () => {
  const records = Array.from({ length: 12 }, (_, i) => ({ id: "approval_" + i, title: "Work " + i, state: "miss" }));
  const user = userEvent.setup();
  mount(url => Response.json(url.includes("result=") ? { result: { ...result, id: "approval_11" } } :
    { ...explore, partial: true, explore: { section: "decisions", records } }), "/user/pulse?view=explore");
  expect(await screen.findByText(/limited selection/)).toBeVisible();
  expect(screen.queryByText(/measured targets/)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Next" }));
  await user.click(screen.getByRole("link", { name: /Work 11/ }));
  await user.click(await screen.findByRole("link", { name: "Back to results" }));
  expect(await screen.findByText("Page 2 of 2")).toBeVisible();
});

it("separates agent runs from worker requests, errors and business results", async () => {
  mount(url => {
    if (url.endsWith("&section=runs")) return Response.json({ sections: [...sections, "runs"], as_of: date, explore: {
      section: "runs", from: date, zone: "UTC", records: [
        { id: "r1", thread_id: "th_1", message_seq: "17", state: "answered", at: date, delegations: { total: 2, errors: 1 } },
        { id: "r2", thread_id: "th_1", state: "cancelled", at: date },
        { id: "r3", thread_id: "th_2", state: "failed", at: date },
        { id: "r4", thread_id: "th_3", state: "done", at: date },
        { id: "r5", thread_id: "th_4", state: "error", at: date },
      ] } });
    return Response.json({ ...explore, sections: [...sections, "runs"] });
  }, "/user/pulse?view=explore");
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: "Agent runs" }));
  expect(await screen.findByText(/1 of 4 runs failed · 1 returned an error · 1 stopped/)).toBeVisible();
  expect(screen.getByText("1 of 2 recorded worker requests failed across 1 run.")).toBeVisible();
  const answered = screen.getByRole("row", { name: /Answered/ });
  expect(within(answered).getByRole("link")).toHaveAttribute("href", "/user/agent?thread=th_1&message_seq=17");
  expect(within(answered).getByText("1 failed", { exact: false })).toBeVisible();
  expect(screen.getByText("Run finished")).toBeVisible();
  expect(screen.getByText("Run failed")).toBeVisible();
  expect(screen.getByText("Returned an error")).toBeVisible();
  expect(screen.queryByText("Target met")).toBeNull();
  expect(screen.queryByText(/0 worker requests/)).toBeNull();
});

const activity = {
  days: ["2026-12-29", "2026-12-30", "2026-12-31", "2027-01-01", "2027-01-02", "2027-01-03", "2027-01-04"],
  verified: [0, 3, 2, 9, 0, 0, 12], unchecked: [0, 1, 1, 0, 0, 0, 3],
  completed: [0, 0, 1, 3, 3, 1, 5], failed: [0, 0, 0, 0, 0, 1, 0],
};
const sources = [...sections, "runs", "activity"];
const activityData = { sections: sources, as_of: date, explore: { section: "activity", zone: "UTC", records: [], activity } };

it("opens the chart, keeps the chosen projection and follows counts to the work for that day", async () => {
  mount(url => {
    if (url.endsWith("&section=activity")) return Response.json(activityData);
    if (url.endsWith("&section=tasks&day=2027-01-04")) return Response.json({ sections: sources, as_of: date,
      explore: { section: "tasks", day: "2027-01-04", from: date, zone: "UTC",
        records: Array.from({ length: 15 }, (_, i) => ({ id: "task_" + i, title: "Batch " + i, state: i < 12 ? "verified" : "unchecked" })) } });
    return Response.json({ ...snapshot, sections: sources, lead });
  });
  const user = userEvent.setup();
  const chart = await screen.findByRole("img", { name: /Verified tasks 26, Unchecked tasks 5, Completed runs 13, Failed runs 1/ });
  expect(screen.getByRole("link", { name: "Open Agent" })).toHaveAttribute("href", "/user/agent");
  expect(screen.getByRole("link", { name: "Review in Inbox" })).toBeVisible();
  expect(screen.getByRole("button", { name: "3D", pressed: true })).toBeVisible();
  await user.click(screen.getByRole("button", { name: "2D" }));
  expect(chart.closest("a")).toHaveAttribute("href", "/user/pulse?view=explore&section=activity&mode=flat");
  await user.click(chart);
  const table = await screen.findByRole("table", { name: "Activity by day" });
  expect(screen.getByRole("button", { name: "2D", pressed: true })).toBeVisible();
  expect(within(table).getByRole("link", { name: /Jan 3 · Agent runs · 1 completed, 1 failed/ })).toHaveAttribute("href", "/user/pulse?view=explore&section=runs&day=2027-01-03");
  await user.click(within(table).getByRole("link", { name: /Jan 4 · Tasks · 12 verified, 3 unchecked/ }));
  expect(await screen.findByText(/Jan 4 · UTC · 12 verified/)).toBeVisible();
  expect(screen.queryByText(/still open/)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Next" }));
  expect(screen.getByText("Batch 14")).toBeVisible();
  expect(screen.getByRole("link", { name: "Back to activity" })).toHaveAttribute("href", "/user/pulse?view=explore&section=activity");
});

it("puts urgent reviews first and omits unavailable run counts", async () => {
  mount(url => url.endsWith("&section=activity") ? Response.json({ ...activityData, partial: true,
    explore: { ...activityData.explore, activity: { days: activity.days, verified: activity.verified, unchecked: activity.unchecked } } })
    : Response.json({ ...snapshot, sections: sources, lead: { ...lead, urgent: true } }));
  const chart = await screen.findByRole("img", { name: /Verified tasks 26/ });
  expect(screen.getByRole("link", { name: "Review in Inbox" }).compareDocumentPosition(chart) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.queryByText("Failed runs")).toBeNull();
  expect(screen.getByText("Run counts unavailable")).toBeVisible();
});

it("keeps an empty week distinct from an unavailable chart and leaves the agent accessible", async () => {
  mount(url => url.endsWith("&section=activity") ? Response.json({ ...activityData, explore: {
    ...activityData.explore, activity: { days: activity.days, completed: Array(7).fill(0), failed: Array(7).fill(0) },
  } }) : Response.json({ sections: ["runs", "activity"], as_of: date }));
  expect(await screen.findByText("No activity recorded in the last 7 days.")).toBeVisible();
  expect(screen.queryByRole("button", { name: "3D" })).toBeNull();
  expect(screen.getByRole("link", { name: "Open Agent" })).toBeVisible();
});

it("leaves decisions actionable if the activity request fails", async () => {
  mount(url => url.endsWith("&section=activity") ? new Response("", { status: 403 })
    : Response.json({ ...snapshot, sections: sources, lead }));
  expect(await screen.findByText(/Activity couldn’t be checked/)).toBeVisible();
  expect(screen.getByRole("link", { name: "Review in Inbox" })).toBeVisible();
});

it("shows timestamps in the selected day’s reporting zone even across midnight", async () => {
  const at = "2027-01-03T22:30:00Z";
  mount(url => {
    expect(url).toMatch(/section=runs&day=2027-01-04$/);
    return Response.json({ sections: ["runs", "activity"], as_of: date,
      explore: { section: "runs", from: at, day: "2027-01-04", zone: "Asia/Tokyo",
        records: [{ id: "abc", thread_id: "test", state: "failed", at }] } });
  }, "/user/pulse?view=explore&section=runs&day=2027-01-04");
  const table = await screen.findByRole("table", { name: "Agent runs" });
  expect(within(table).getByText(/Jan 4.*7:30/)).toBeVisible();
  expect(screen.getByText(/Jan 4 · Asia\/Tokyo · 1 of 1 run/)).toBeVisible();
  expect(within(table).getByRole("link")).toHaveAttribute("href", "/user/agent?thread=test");
});

it("offers the live chart when a bookmarked day has aged out", async () => {
  mount(() => Response.json({ sections: sources, as_of: date }), "/user/pulse?view=explore&section=tasks&day=2026-12-25");
  expect(await screen.findByText(/Choose a date from the last 7 days/)).toBeVisible();
  expect(screen.getByRole("link", { name: "Back to activity" })).toHaveAttribute("href", "/user/pulse?view=explore&section=activity");
});

it("explains one projected change without refreshing or applying it", async () => {
  mount(() => Response.json({ ...snapshot, lead: { ...lead, requested_at: "2027-01-04T15:40:00Z", effect: "update",
    measure: { name: "Queued panels", unit: "panels", comparison: "at most", target: "32", before: "9007199254740993", projected: "0" } } }));
  const card = await screen.findByRole("region", { name: /scheduled change/i });
  expect(card).toHaveTextContent("Queued panels");
  expect(card).toHaveTextContent("Projected 9,007,199,254,740,993");
  expect(card).toHaveTextContent("0 panels");
  expect(card).toHaveTextContent("Target at most 32 panels");
  expect(card).toHaveTextContent("Requested 1 hr 20 min ago");
  expect(card).not.toHaveTextContent("Check which records");
  expect(card).not.toHaveTextContent("Target met");
  const link = screen.getByRole("link", { name: "Review in Inbox" });
  expect(new URL(link.href).pathname).toBe("/user/inbox");
  expect(Object.fromEntries(new URL(link.href).searchParams)).toEqual({ review: "approval_1", "review-account": "55", from: "pulse" });
  expect(fetch).toHaveBeenCalledOnce();
});

it("keeps a live threshold distinct from a projection in the queue", async () => {
  mount(() => Response.json({ ...snapshot, items: [{ ...lead, trigger: {
    name: "Pending reviews", count: "0", direction: "below", threshold: 4,
  } }, { id: "approval_2", kind: "check_commit" }] }), "/user/pulse?view=queue");
  const queue = await screen.findByRole("region", { name: "Decisions for you" });
  expect(queue).toHaveTextContent("0 at the latest check, below the threshold of 4");
  expect(queue).toHaveTextContent("Check before trying again");
  expect(queue).not.toHaveTextContent("Projected");
  expect(queue).not.toHaveTextContent("Requested");
});

it("uses only recorded endpoints for the completed review duration", async () => {
  mount(() => Response.json({ ...snapshot, result: { ...result,
    requested_at: "2027-01-04T14:00:00Z", decision_at: "2027-01-04T14:07:00Z", at: date } }), focusPath);
  expect(await screen.findByText("Waited 7 min for review.")).toBeVisible();
  expect(screen.queryByText(/Waited 3 hr/)).toBeNull();
});

it("labels follow-up targets without implying a simulated or verified result", async () => {
  mount(() => Response.json({ ...snapshot, lead: { ...lead, measure: {
    name: "Unmatched entries", unit: "entries", comparison: "at most", target: "0", before: "4",
  } } }));
  expect(await screen.findByText("Target at most 0 entries")).toBeVisible();
  expect(screen.queryByText(/Projected|Target met|Requested/)).toBeNull();
});
