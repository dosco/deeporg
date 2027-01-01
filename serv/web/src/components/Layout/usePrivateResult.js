import { useCallback, useLayoutEffect, useRef, useState } from "react";

// Both places a human can open a grant use the same disclosure window.
// A response can arrive after the page was hidden and restored. Invalidate
// the pending open too, even when no result was visible at pagehide.
export function usePrivateResult(scope) {
  const [result, setResult] = useState(null);
  const generation = useRef(0);
  const close = useCallback(() => {
    generation.current++;
    setResult(null);
  }, []);

  useLayoutEffect(() => {
    close();
    document.addEventListener("visibilitychange", close);
    window.addEventListener("pagehide", close);
    return () => {
      generation.current++;
      document.removeEventListener("visibilitychange", close);
      window.removeEventListener("pagehide", close);
    };
  }, [scope, close]);

  useLayoutEffect(() => {
    if (!result) return;
    const timer = setTimeout(close, Math.max(0, result.until - Date.now()));
    return () => clearTimeout(timer);
  }, [result, close]);

  function begin(grant) {
    close();
    const id = generation.current;
    return data => {
      const now = Date.now();
      const until = Math.min(now + 60000, grant.expires_at * 1000);
      if (generation.current !== id || !data || document.hidden || !(until > now)) return;
      setResult({ scope, id: grant.id, authority: grant.authority, data, until });
    };
  }

  return { result: result && result.scope === scope && result.until > Date.now() ? result : null, begin, close };
}
