import { createGraphiQLFetcher } from "@graphiql/toolkit";
import { getOperationAST, parse } from "graphql";
import { accountURL } from "./accounts";
import { RequestError } from "./graphql";
import { readEvents } from "./sse";

const endpoint = import.meta.env.VITE_DEFAULT_ENDPOINT || "/api/v1/graphql";

// GraphiQL expects an observable for subscriptions. Use the same scoped POST
// as a query so the server authenticates the session and watches membership.
export function workbenchFetcher(account) {
  const url = window.location.origin + accountURL(endpoint, account);
  const query = createGraphiQLFetcher({ url });
  let active;
  function fetcher(params, options = {}) {
    // Running immediately after an edit can leave GraphiQL's cached AST and
    // operation name one edit behind. Choose the transport from the sent text.
    const doc = parse(params.query);
    const operation = getOperationAST(doc, params.operationName) ?? getOperationAST(doc);
    if (operation?.operation !== "subscription") return query(params, { ...options, documentAST: doc });

    return {
      subscribe(observer) {
        active?.abort();
        const controller = new AbortController();
        active = controller;
        const { signal } = controller;
        const headers = new Headers(options.headers);
        headers.set("Content-Type", "application/json");
        headers.set("Accept", "text/event-stream");
        async function stream() {
          const response = await fetch(url, {
            method: "POST", credentials: "same-origin", headers, signal,
            body: JSON.stringify(params),
          });
          if (!response.ok || !response.body || !response.headers.get("Content-Type")?.includes("text/event-stream")) {
            throw new RequestError(`Subscription failed (${response.status})`, { status: response.status });
          }
          for await (const frame of readEvents(response)) {
            if (signal.aborted) return;
            if (frame.event === "next") observer.next(frame.data);
          }
          if (!signal.aborted) observer.complete();
        }
        stream().catch((error) => {
          if (!signal.aborted) observer.error(error);
        });
        return { unsubscribe: () => controller.abort() };
      },
    };
  }
  fetcher.stop = () => active?.abort();
  return fetcher;
}
