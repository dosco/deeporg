import { afterEach, expect, it, vi } from "vitest";
import { completeQuery, runOperation } from "./workbench";

const query = '# query Read { ok }\n subscription Changes { orders { id } }';
const params = { query, operationName: "Changes" };
const options = () => ({ signal: new AbortController().signal, onResult: vi.fn() });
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
  const sink = options();
  await runOperation("71", params, sink);
  const [url, request] = fetch.mock.calls[0];
  expect(url).toBe("/api/v1/accounts/71/graphql");
  expect(request.method).toBe("POST");
  expect(request.credentials).toBe("same-origin");
  expect(request.headers.get("Accept")).toBe("text/event-stream");
  expect(JSON.parse(request.body)).toEqual(params);
  expect(sink.onResult).toHaveBeenCalledWith({ data: { city: "Zürich" } });
  expect(cancel).toHaveBeenCalledOnce();
});

it("drops a late response after cancellation", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ data: { secret: 42 } })));
  const controller = new AbortController();
  const onResult = vi.fn();
  const running = runOperation("31", { query: "{ orders { id } }" }, { signal: controller.signal, onResult });
  controller.abort();
  await running;
  expect(fetch.mock.calls[0][1].signal.aborted).toBe(true);
  expect(onResult).not.toHaveBeenCalled();
});

it("reports revocation without retrying in another account", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => new Response("", { status: 403 })));
  const sink = options();
  await expect(runOperation("18", params, sink)).rejects.toMatchObject({ status: 403 });
  expect(fetch).toHaveBeenCalledOnce();
  expect(sink.onResult).not.toHaveBeenCalled();
});

it("uses the current text to send queries and mutations with variables and headers over HTTP", async () => {
  const payload = { data: { ok: true }, errors: [{ message: "partial" }] };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(payload)));
  for (const query of ['query Read { ok }', 'mutation Write { ok }', '{ orders { id } }']) {
    const sink = options();
    const body = { query, variables: { limit: 2 }, operationName: "Changes" };
    await runOperation("9", body, { ...sink, headers: { "X-Request-ID": "a", Accept: "text/event-stream" } });
    const [url, request] = fetch.mock.lastCall;
    expect(url).toBe("/api/v1/accounts/9/graphql");
    expect(request.headers.get("Accept")).toBe("application/json");
    expect(request.headers.get("X-Request-ID")).toBe("a");
    expect(JSON.parse(request.body)).toEqual(body);
    expect(sink.onResult).toHaveBeenCalledWith(payload);
  }
});

it("scopes completion to the exact account with its own abort signal", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json([{ label: "price" }])));
  const { signal } = new AbortController();
  const cursor = { operation: "query", path: ["orders"], scope: "field", prefix: "pr" };
  expect(await completeQuery("9007199254740993", cursor, signal)).toEqual([{ label: "price" }]);
  expect(fetch).toHaveBeenCalledWith("/api/v1/accounts/9007199254740993/graphql/complete", expect.objectContaining({
    method: "POST", credentials: "same-origin", signal, body: JSON.stringify(cursor),
  }));
});
