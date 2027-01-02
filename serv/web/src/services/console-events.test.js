import { afterEach, expect, it, vi } from "vitest";
import { followConsole } from "./console-events";

let stop;
afterEach(() => {
  stop?.();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function start() {
  vi.useFakeTimers();
  const client = { invalidateQueries: vi.fn(), clear: vi.fn() };
  const streams = [];
  vi.stubGlobal("fetch", vi.fn(async (url, { signal }) => ({
    ok: true,
    body: new ReadableStream({
      start(controller) {
        streams.push(controller);
        signal.addEventListener("abort", () => controller.error(new Error("aborted")));
      },
    }),
  })));
  stop = followConsole(client, "9007199254740993");
  const send = (event, data = true) => {
    streams.at(-1).enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  };
  return { client, streams, send };
}

it("shares one stream, batches related hints and never polls a healthy connection", async () => {
  const { client, send } = start();
  expect(fetch.mock.calls[0][0]).toBe("/api/v1/console/events?account=9007199254740993");
  send("ready");
  for (let i = 0; i < 4; i++) {
    await vi.advanceTimersByTimeAsync(25000);
    send("ping");
  }
  expect(client.invalidateQueries).toHaveBeenCalledOnce();
  client.invalidateQueries.mockClear();
  send("invalidate", ["tasks", "unrecognized"]);
  send("invalidate", ["tasks"]);
  await vi.advanceTimersByTimeAsync(100);
  expect(client.invalidateQueries.mock.calls.map(([filter]) => filter.queryKey)).toEqual([
    ["mission", "tasks"], ["mission", "task"], ["mission", "task-entries"], ["pulse"],
  ]);
  expect(fetch).toHaveBeenCalledOnce();
});

it("resyncs on reconnect, clears old grants and stops on access change", async () => {
  const { client, streams, send } = start();
  send("ready");
  streams[0].close();
  await vi.advanceTimersByTimeAsync(1100);
  expect(fetch).toHaveBeenCalledTimes(2);
  send("ready");
  send("access", null);
  await vi.advanceTimersByTimeAsync(65000);
  expect(client.clear).toHaveBeenCalledOnce();
  expect(client.invalidateQueries.mock.calls).toEqual([[], [], [{ queryKey: ["console-bootstrap"] }]]);
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("detects a stalled stream, falls back and cancels pending retries on unmount", async () => {
  const { client, send } = start();
  send("ready");
  await vi.advanceTimersByTimeAsync(92000);
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(client.invalidateQueries.mock.calls.length).toBeGreaterThan(1);
  stop();
  expect(fetch.mock.calls[1][1].signal.aborted).toBe(true);
  await vi.advanceTimersByTimeAsync(65000);
  expect(fetch).toHaveBeenCalledTimes(2);
});

it("refreshes extension settings and pending recommendations from one scoped hint", async () => {
  const { client, send } = start();
  send("invalidate", ["extensions", "extensions"]);
  await vi.advanceTimersByTimeAsync(100);
  expect(client.invalidateQueries.mock.calls).toEqual(["lead-extensions", "agent-profiles", "bot-directory", "bot-memory", "bot-publication"].map((name) => [{ queryKey: [name], coalesce: true }]));
});
