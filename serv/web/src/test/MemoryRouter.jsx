import React, { useCallback, useState } from "react";
import { RouterContext } from "@/app/router";

// Isolate page tests from the browser URL and other mounted pages.
export function MemoryRouter({ initialEntries = ["/"], children }) {
  const [location, setLocation] = useState(() => new URL(initialEntries.at(-1), window.location.origin));
  const navigate = useCallback(to => setLocation(previous => new URL(to, previous)), []);
  return <RouterContext.Provider value={{ location, navigate }}>{children}</RouterContext.Provider>;
}
