import React, { act } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider, useQuery, useInfiniteQuery, useMutation } from "./query";

afterEach(cleanup);

function Record({ id, read, ...options }) {
  const query = useQuery({ queryKey: ["records", id], queryFn: read, ...options });
  return <div>{query.isLoading ? "pending" : query.data}</div>;
}

function show(client, children) {
  return <React.StrictMode><QueryClientProvider client={client}>{children}</QueryClientProvider></React.StrictMode>;
}

it("shares concurrent reads and rejects out-of-order results after prefix invalidation", async () => {
  const client = new QueryClient();
  const old = Promise.withResolvers();
  const read = vi.fn().mockReturnValueOnce(old.promise).mockResolvedValueOnce("current");
  render(show(client, <><Record id="A" read={read} /><Record id="A" read={read} /></>));
  await waitFor(() => expect(read).toHaveBeenCalledTimes(1));
  await act(async () => {
    await client.invalidateQueries({ queryKey: ["records"] });
    old.resolve("obsolete");
    await old.promise;
  });
  expect(screen.getAllByText("current")).toHaveLength(2);
  expect(read).toHaveBeenCalledTimes(2);
});

it("invalidates inactive keys without fetching disabled queries", async () => {
  const client = new QueryClient();
  const read = vi.fn().mockResolvedValue("new");
  const key = ["records", ["account", "membership"]];
  client.setQueryData(key, "cached");
  const view = (enabled) => show(client, <Record id={key[1]} read={read} enabled={enabled} staleTime={Infinity} />);
  const { rerender } = render(view(false));
  await act(() => client.invalidateQueries({ queryKey: key }));
  expect(read).not.toHaveBeenCalled();
  rerender(view(true));
  await screen.findByText("new");
  expect(read).toHaveBeenCalledOnce();
});

it("aborts sensitive reads and discards late results across grants", async () => {
  const client = new QueryClient();
  const old = Promise.withResolvers();
  const read = vi.fn().mockReturnValueOnce(old.promise).mockResolvedValueOnce("new");
  const view = (id) => show(client, <Record id={id} read={read} gcTime={0} />);
  const { rerender } = render(view("A:1"));
  await waitFor(() => expect(read).toHaveBeenCalledOnce());
  rerender(view("A:2"));
  await screen.findByText("new");
  await waitFor(() => expect(read.mock.calls[0][0].signal.aborted).toBe(true));
  await act(async () => {
    old.resolve("old");
    await old.promise;
  });
  expect(screen.getByText("new")).toBeTruthy();
  expect(client.rows.size).toBe(1);
});

it("prevents pending reads and mutation callbacks from repopulating a cleared session", async () => {
  const client = new QueryClient();
  const old = Promise.withResolvers();
  const callback = vi.fn();
  const request = vi.fn(() => old.promise);
  function Write() {
    const { mutate } = useMutation({ mutationFn: request, onSuccess: callback });
    return <button onClick={() => mutate()}>go</button>;
  }
  render(show(client, <><Write /><Record id="A" read={request} /></>));
  await act(async () => screen.getByText("go").click());
  expect(request).toHaveBeenCalledTimes(2);
  await act(async () => {
    client.clear();
    old.resolve("old");
    await old.promise;
  });
  expect(callback).not.toHaveBeenCalled();
  expect(screen.queryByText("old")).toBeNull();
});

it("rebuilds versioned cursor pages on focus and hides the transcript on revocation", async () => {
  const read = vi.fn().mockResolvedValueOnce("one").mockResolvedValueOnce("two")
    .mockResolvedValueOnce("replaced").mockRejectedValueOnce(new Error("denied"));
  function Pages() {
    const query = useInfiniteQuery({
      queryKey: ["thread", "member"], queryFn: read, gcTime: 0, refetchOnWindowFocus: "always",
      getNextPageParam: (page) => page === "one" ? "cursor" : undefined,
    });
    return <button onClick={query.fetchNextPage}>{query.isError ? "revoked" : query.data?.pages.join(" ")}</button>;
  }
  render(show(new QueryClient(), <Pages />));
  await act(async () => (await screen.findByText("one")).click());
  await screen.findByText("one two");
  expect(read.mock.calls[1][0].pageParam).toBe("cursor");
  const focus = () => act(async () => { document.dispatchEvent(new Event("visibilitychange")); });
  await focus();
  expect(screen.getByText("replaced")).toBeTruthy();
  await focus();
  expect(screen.getByText("revoked")).toBeTruthy();
  expect(screen.queryByText("replaced")).toBeNull();
});

it("batches hints during a slow read into one follow-up without starving the result", async () => {
  const client = new QueryClient();
  const slow = Promise.withResolvers();
  const read = vi.fn().mockReturnValueOnce(slow.promise).mockResolvedValueOnce("current");
  render(show(client, <Record id="A" read={read} />));
  await waitFor(() => expect(read).toHaveBeenCalledOnce());
  await act(async () => {
    const refreshes = Array.from({ length: 5 }, () => client.invalidateQueries({ queryKey: ["records"], coalesce: true }));
    expect(read.mock.calls[0][0].signal.aborted).toBe(false);
    slow.resolve("initial");
    await Promise.all(refreshes);
  });
  expect(read).toHaveBeenCalledTimes(2);
  expect(screen.getByText("current")).toBeTruthy();
});
