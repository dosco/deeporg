import React from "react";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { MemoryRouter } from "@/test/MemoryRouter";
import { InboxRoutineReport } from "./RoutineTeamDelivery";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { visibleItems, workspaceDefinitions } from "../app/workspaces";
import { NotificationItem, inboxSummary, relativeTime } from "./Inbox";

afterEach(cleanup);

describe("inbox", () => {
  it("shows the Inbox item when the server grants notifications or reviews", () => {
    const user = workspaceDefinitions.user;
    expect(visibleItems(user, null).map((item) => item.label)).not.toContain("Inbox");
    const granted = { workspaces: [{ id: "user", capabilities: ["gj_notification"] }] };
    expect(visibleItems(user, granted).map((item) => item.label)).toContain("Inbox");
    const reviews = { workspaces: [{ id: "user", capabilities: ["gj_review"] }] };
    expect(visibleItems(user, reviews).map((item) => item.label)).toContain("Inbox");
  });

  it("emphasizes unseen notifications and opens their link", async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const onToggleSeen = vi.fn();
    render(
      <NotificationItem
        item={{ id: "n1", kind: "routine_answer", title: "Failed invoices fired", body: "Two invoices failed twice.", link: "/user/agent?thread=t1", seen: false, created_at: new Date().toISOString() }}
        onOpen={onOpen}
        onToggleSeen={onToggleSeen}
      />,
    );
    expect(screen.getByRole("heading", { name: "Failed invoices fired" }).className).toContain("font-semibold");
    await user.click(screen.getByRole("button", { name: "Open" }));
    expect(onOpen).toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Mark seen" }));
    expect(onToggleSeen).toHaveBeenCalled();
  });

  it("never says nothing new above a list that is still there", () => {
    expect(inboxSummary(2, 5)).toBe("2 new");
    expect(inboxSummary(0, 2)).toBe("All read · 2 earlier");
    expect(inboxSummary(0, 0)).toBeUndefined();
  });

  it("reads times relative to now", () => {
    const now = Date.parse("2026-11-09T12:00:00Z");
    expect(relativeTime("2026-11-09T11:59:40Z", now)).toBe("just now");
    expect(relativeTime("2026-11-09T09:00:00Z", now)).toMatch(/3 hours ago/);
  });
});

it("opens only the read-only report behind a scheduled Inbox notice", async () => {
  const client = new QueryClient({defaultOptions:{queries:{retry:false}}});
  vi.stubGlobal("fetch",vi.fn(async url => {
    expect(url).toBe("/api/v1/notifications/n1/routine-report");
    return Response.json({document_report:{
      document:{id:"orders",revision:2,title:"Monday orders",blocks:[{id:"n",kind:"metric",field:"count",source:"q"}]},
      capture:"frozen",snapshot:{mode:"frozen",finished_at:"2026-12-07T17:00:00Z",results:{q:{rows:[{count:745}]}}},
    }});
  }));
  try {
    render(<QueryClientProvider client={client}><MemoryRouter><InboxRoutineReport id="n1" viewer="bob" onClose={vi.fn()}/></MemoryRouter></QueryClientProvider>);
    expect(await screen.findByText("Monday orders")).toBeVisible();
    expect(screen.getByText("745")).toBeVisible();
    expect(screen.queryByText(/Ask about|Schedule this report|Edit text/)).toBeNull();
  } finally { cleanup(); client.clear(); vi.unstubAllGlobals(); }
});
