import React, { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";

// Console keys are tuples of JSON values. One entry owns the last snapshot
// and in-flight read, even when several components are observing that key.
const Context = createContext(null);
const empty = { data: undefined, error: null, dataUpdatedAt: 0, isFetching: false };

export function QueryClientProvider({ client, children }) {
  useEffect(() => {
    const refresh = () => {
      if (!document.hidden) client.refreshVisible();
    };
    document.addEventListener("visibilitychange", refresh);
    window.addEventListener("online", refresh);
    return () => {
      document.removeEventListener("visibilitychange", refresh);
      window.removeEventListener("online", refresh);
    };
  }, [client]);
  return <Context.Provider value={client}>{children}</Context.Provider>;
}

export function useQueryClient() {
  return useContext(Context);
}

function publish(row, patch) {
  row.state = { ...row.state, ...patch };
  for (const notify of row.watch.keys()) notify();
}

function cancel(row) {
  row.controller?.abort();
  row.controller = row.request = null;
  row.dirty = false;
}

function update(row, data) {
  const dataUpdatedAt = Math.max(Date.now(), row.state.dataUpdatedAt + 1);
  publish(row, { data, dataUpdatedAt, error: null, isFetching: false });
}

function stale(row, options) {
  return !row.state.dataUpdatedAt || Date.now() - row.state.dataUpdatedAt >= (options.staleTime ?? 0);
}

function active(row, focus = false) {
  for (const { current } of row.watch.values()) {
    if (current.enabled === false) continue;
    if (!focus || current.refetchOnWindowFocus === "always" || stale(row, current)) return current;
  }
}

// A canceled fetch may still resolve if a service doesn't consume its signal.
// Only the current read can publish, including after sign-out or a cache write.
function load(row, options, restart = false) {
  if (restart) cancel(row);
  if (row.request) return row.request;
  const controller = row.controller = new AbortController();
  const { signal } = controller;
  async function read() {
    for (let attempt = 0; !signal.aborted; attempt++) {
      try {
        const data = await options.queryFn({ queryKey: row.key, signal });
        if (!signal.aborted) update(row, data);
      } catch (error) {
        if (signal.aborted) break;
        const denied = [401, 403, 404].includes(error?.status);
        if (!denied && attempt < (options.retry ?? 0)) {
          await new Promise((resolve) => setTimeout(resolve, 1000));
          continue;
        }
        publish(row, { ...(denied || options.gcTime === 0 ? empty : {}), error, isFetching: false });
      }
      break;
    }
    return row.state;
  }
  row.request = Promise.resolve().then(read).finally(() => {
    if (controller !== row.controller) return;
    row.request = null;
    if (row.dirty) {
      row.dirty = false;
      const next = active(row);
      if (next) return load(row, next);
      publish(row, { dataUpdatedAt: 0 });
    }
  });
  publish(row, { isFetching: true });
  return row.request;
}

export class QueryClient {
  rows = new Map();
  generation = 0;

  constructor({ defaultOptions } = {}) {
    this.defaults = defaultOptions?.queries;
  }

  get(key) {
    const id = JSON.stringify(key);
    if (!this.rows.has(id)) {
      const row = { id, key, state: empty, watch: new Map() };
      this.rows.set(id, row);
      this.release(row);
    }
    return this.rows.get(id);
  }

  release(row, ttl = 300000) {
    row.gc = setTimeout(() => {
      if (!row.watch.size && this.rows.get(row.id) === row) {
        cancel(row);
        this.rows.delete(row.id);
      }
    }, ttl);
  }

  clear() {
    this.generation++;
    for (const row of this.rows.values()) {
      cancel(row);
      clearTimeout(row.gc);
      if (row.watch.size) publish(row, empty);
      else this.rows.delete(row.id);
    }
  }

  refreshVisible() {
    for (const row of this.rows.values()) {
      const options = active(row, true);
      if (options) load(row, options);
    }
  }

  invalidateQueries({ queryKey = [], coalesce = false } = {}) {
    const work = [];
    for (const row of this.rows.values()) {
      if (!queryKey.every((part, i) => JSON.stringify(part) === JSON.stringify(row.key[i]))) continue;
      const options = active(row);
      // A busy stream must not repeatedly restart a slow HTTP request.
      // Remember one follow-up read for all hints received during the fetch.
      if (options && coalesce && row.request) {
        row.dirty = true;
        work.push(row.request);
      } else if (options) {
        work.push(load(row, options, true));
      } else {
        cancel(row);
        publish(row, { dataUpdatedAt: 0, isFetching: false });
      }
    }
    return Promise.all(work);
  }

  setQueryData(key, value) {
    const row = this.get(key);
    const data = typeof value === "function" ? value(row.state.data) : value;
    if (data !== undefined) {
      cancel(row);
      update(row, data);
    }
  }
}

export function useQuery(options) {
  const client = useQueryClient();
  const row = client.get(options.queryKey);
  const config = { ...client.defaults, ...options };
  const ref = useRef(config);
  useLayoutEffect(() => { ref.current = config; });
  const subscribe = useCallback((notify) => {
    clearTimeout(row.gc);
    row.watch.set(notify, ref);
    return () => {
      row.watch.delete(notify);
      if (!row.watch.size) client.release(row, config.gcTime);
    };
  }, [client, row, config.gcTime]);
  const state = useSyncExternalStore(subscribe, () => row.state);
  const enabled = config.enabled !== false;
  const refetch = useCallback(() => load(row, ref.current, true), [row]);
  useEffect(() => {
    if (enabled && (ref.current.refetchOnMount === "always" || stale(row, ref.current))) load(row, ref.current);
  }, [row, enabled]);

  useEffect(() => {
    if (!enabled || !config.refetchInterval) return;
    const timer = setInterval(() => {
      if (!document.hidden) load(row, ref.current);
    }, config.refetchInterval);
    return () => clearInterval(timer);
  }, [row, enabled, config.refetchInterval]);

  const isPending = state.data === undefined && !state.error;
  const isLoading = enabled && isPending;
  return { ...state, isLoading, isPending, isFetching: state.isFetching || isLoading, isError: !!state.error, isSuccess: !isPending && !state.error, refetch };
}

export function useMutation(options) {
  const client = useQueryClient();
  const [state, setState] = useState({});
  const sequence = useRef(0);
  const ref = useRef(options);
  useLayoutEffect(() => { ref.current = options; });
  useLayoutEffect(() => () => { sequence.current++; }, []);
  const reset = useCallback(() => {
    sequence.current++;
    setState({});
  }, []);

  const mutateAsync = useCallback(async (variables, extra = {}) => {
    const id = ++sequence.current;
    const generation = client.generation;
    const config = ref.current;
    const current = () => sequence.current === id && client.generation === generation;
    // All successful writes can invalidate the cache. Only the latest one
    // updates this component, and nothing crosses a session change.
    async function call(name, ...args) {
      if (client.generation === generation) await config[name]?.(...args);
      if (current()) await extra[name]?.(...args);
    }
    setState({ isPending: true, variables });
    let data, context, error;
    try {
      context = await config.onMutate?.(variables);
      if (client.generation !== generation) return;
      data = await config.mutationFn(variables);
      await call("onSuccess", data, variables, context);
      return data;
    } catch (cause) {
      error = cause;
      await call("onError", error, variables, context);
      throw cause;
    } finally {
      await call("onSettled", data, error, variables, context);
      if (current()) setState({ variables, data, context, error, isPending: false, isSuccess: !error, isError: !!error });
    }
  }, [client]);
  const mutate = useCallback((...args) => { mutateAsync(...args).catch(() => {}); }, [mutateAsync]);
  return { ...state, reset, mutate, mutateAsync };
}

// Shared transcripts have versioned cursors. Rebuild the visible pages from
// the first page on revalidation so a changed grant cannot mix two versions.
export function useInfiniteQuery(options) {
  const row = useQueryClient().get(options.queryKey);
  const query = useQuery({
    ...options,
    queryFn: async (args) => {
      const pages = [];
      let pageParam = options.initialPageParam;
      do {
        const page = await options.queryFn({ ...args, pageParam });
        pages.push(page);
        pageParam = options.getNextPageParam(page);
      } while (pageParam != null && pages.length < row.state.data?.pages.length && !args.signal.aborted);
      return { pages };
    },
  });
  const pages = query.data?.pages;
  const pageParam = pages && options.getNextPageParam(pages.at(-1));
  const fetchNextPage = () => load(row, {
    ...options,
    queryFn: async (args) => ({ pages: [...pages, await options.queryFn({ ...args, pageParam })] }),
  });
  return { ...query, hasNextPage: pageParam != null, fetchNextPage };
}
