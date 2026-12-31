import React from "react";
import { afterEach, expect, it, vi } from "vitest";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@/lib/query";
import { applyInboxDelta, useInboxNotifications } from "./notifications";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it("handles edits, removals, reordered rows and a new account scope", () => {
  const rows = applyInboxDelta(null, {reset:true, upserted:[{id:"a"},{id:"b"},{id:"c"}], order:["b","a","c"]});
  const next = applyInboxDelta(rows, {upserted:[{id:"a",seen:true}], deleted:["c"], order:["a","b"]});
  expect(next).toEqual([{id:"a",seen:true},{id:"b"}]);
  expect(next[1]).toBe(rows[0]);
  expect(applyInboxDelta(next, {reset:true,order:[]})).toEqual([]);
  expect(() => applyInboxDelta(next, {order:["a","x"]})).toThrow();
});

it("uses the scoped Inbox stream until it closes, then reads the list over HTTP", async () => {
  let stream;
  const client = new QueryClient();
  const bootstrap = {identity:{authenticated:true}, directory:{accounts:[{id:"1",membership_id:"9",inbox_notifications:true}]}};
  vi.stubGlobal("fetch", vi.fn(async url => url.endsWith("?sync=1")
    ? new Response(new ReadableStream({start(c){stream=c;}}), {headers:{"Content-Type":"text/event-stream"}})
    : Response.json({notifications:[{id:"b"}],unseen_count:0})));
  const {result} = renderHook(() => useInboxNotifications(bootstrap, "me", true), {
    wrapper: ({children}) => <QueryClientProvider client={client}>{children}</QueryClientProvider>,
  });
  expect(fetch).toHaveBeenCalledWith("/api/v1/inbox/notifications?sync=1", expect.anything());
  const send = data => stream.enqueue(new TextEncoder().encode("event: inbox\ndata: " + JSON.stringify(data) + "\n\n"));
  send({reset:true,order:["a"],upserted:[{id:"a"}],unseen_count:1});
  await waitFor(() => expect(result.current.data?.unseen_count).toBe(1));
  await act(() => client.invalidateQueries({queryKey:["notifications"]}));
  expect(fetch).toHaveBeenCalledTimes(1);
  stream.close();
  await waitFor(() => expect(result.current.data?.notifications).toEqual([{id:"b"}]));
  expect(fetch).toHaveBeenCalledTimes(2);
});
