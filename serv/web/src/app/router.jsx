import React, { createContext, useCallback, useContext, useMemo, useSyncExternalStore } from "react";
import { navigate, subscribeToLocation } from "./history";

export const RouterContext = createContext(null);

export function BrowserRouter({ children }) {
  const href = useSyncExternalStore(subscribeToLocation, () => window.location.href);
  const state = useSyncExternalStore(subscribeToLocation, () => window.history.state);
  const value = useMemo(() => {
    const { pathname, search, hash } = new URL(href);
    // Console routes have fixed paths. Keep query values and fragments intact.
    const path = pathname.toLowerCase().replace(/\/+$/, "") || "/";
    return { location: { pathname: path, search, hash, state }, navigate };
  }, [href, state]);
  return <RouterContext.Provider value={value}>{children}</RouterContext.Provider>;
}

export function useLocation() {
  return useContext(RouterContext)?.location;
}

export function useNavigate() {
  return useContext(RouterContext).navigate;
}

export function useSearchParams() {
  const { pathname, search } = useLocation();
  const go = useNavigate();
  const params = useMemo(() => new URLSearchParams(search), [search]);
  const setParams = useCallback((next, options) => {
    const value = typeof next === "function" ? next(new URLSearchParams(search)) : next;
    const query = new URLSearchParams(value).toString();
    go(query ? pathname + "?" + query : pathname, options);
  }, [go, pathname, search]);
  return [params, setParams];
}

export function Link({ to, onClick, ...props }) {
  const go = useNavigate();
  function follow(event) {
    onClick?.(event);
    const link = event.currentTarget;
    if (event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey ||
        event.shiftKey || event.altKey || (link.target && link.target !== "_self") ||
        link.hasAttribute("download") || link.origin !== window.location.origin || to.startsWith("#")) return;
    event.preventDefault();
    go(to);
  }
  return <a {...props} href={to} onClick={follow} />;
}
