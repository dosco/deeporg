import { afterEach, expect, it, vi } from "vitest";
import { parse } from "graphql";
import { fetcherReturnToPromise } from "@graphiql/toolkit";
import { workbenchFetcher } from "./workbench";

const query = "subscription Changes { orders { id } }";
const params = { query, operationName: "Changes" };
const options = { documentAST: parse(query) };
const observer = () => ({ next: vi.fn(), complete: vi.fn(), error: vi.fn() });

afterEach(() => vi.unstubAllGlobals());

it("streams signed-in subscriptions for the active account and stops at complete", async () => {
  const content = ': ping\n\nevent: next\r\ndata: {"data":{"city":"Zürich"}}\r\n\r\nevent: complete\ndata: \n\n';
  const cancel = vi.fn();
  vi.stubGlobal("fetch", vi.fn(async () => new Response(new ReadableStream({
    start(controller) {
      for (const byte of new TextEncoder().encode(content)) controller.enqueue(Uint8Array.of(byte));
    },
    cancel,
  }), { headers: { "Content-Type": "text/event-stream" } })));
  const sink = observer();
  workbenchFetcher("71")(params, options).subscribe(sink);
  await vi.waitFor(() => expect(sink.complete).toHaveBeenCalledOnce());
  const [url, request] = fetch.mock.calls[0];
  expect(url).toBe(window.location.origin + "/api/v1/accounts/71/graphql");
  expect(request.method).toBe("POST");
  expect(request.credentials).toBe("same-origin");
  expect(request.headers.get("Accept")).toBe("text/event-stream");
  expect(JSON.parse(request.body)).toEqual(params);
  expect(sink.next).toHaveBeenCalledWith({ data: { city: "Zürich" } });
  expect(sink.error).not.toHaveBeenCalled();
  expect(cancel).toHaveBeenCalledOnce();
});

it("aborts an idle subscription on stop or account switch", async () => {
  vi.stubGlobal("fetch", vi.fn((_, { signal }) => new Promise((_, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason));
  })));
  const account = workbenchFetcher("31");
  const sink = observer();
  const first = account(params, options).subscribe(sink);
  first.unsubscribe();
  account(params, options).subscribe(sink);
  account.stop();
  expect(fetch.mock.calls.map(([, req]) => req.signal.aborted)).toEqual([true, true]);
  await Promise.resolve();
  expect(sink.next).not.toHaveBeenCalled();
  expect(sink.error).not.toHaveBeenCalled();
});

it("selects the current transport even before the editor refreshes its parsed query", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response('{"data":{"ok":true}}', { headers: { "Content-Type": "application/json" } })));
  const editor = workbenchFetcher("31");
  const previous = "query Read { ok }";
  const subscription = editor({ query, operationName: "Read" }, { documentAST: parse(previous) });
  expect(subscription.subscribe).toBeTypeOf("function");
  const response = await fetcherReturnToPromise(editor({ query: previous, operationName: "Changes" }, options));
  expect(response.data.ok).toBe(true);
  expect(fetch).toHaveBeenCalledOnce();
});

it("reports revocation without retrying in another account", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response("", { status: 403 })));
  const sink = observer();
  workbenchFetcher("18")(params, options).subscribe(sink);
  await vi.waitFor(() => expect(sink.error).toHaveBeenCalledWith(expect.objectContaining({ status: 403 })));
  expect(fetch).toHaveBeenCalledOnce();
  expect(sink.next).not.toHaveBeenCalled();
});

it("keeps named queries and schema introspection on normal HTTP", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response('{"data":{"ok":true}}', { headers: { "Content-Type": "application/json" } })));
  const editor = workbenchFetcher("9");
  for (const operationName of ["Read", "IntrospectionQuery"]) {
    const doc = "query " + operationName + " { ok }";
    const result = await fetcherReturnToPromise(editor({ query: doc, operationName }, { documentAST: parse(doc) }));
    expect(result).toEqual({ data: { ok: true } });
  }
  expect(fetch).toHaveBeenCalledTimes(2);
});
