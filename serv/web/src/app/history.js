// The browser only fires popstate for history traversal. Notify the console
// after our own writes too, including URL cleanup during account selection.
const changed = "deeporg:navigate";

export function subscribeToLocation(sync) {
  window.addEventListener("popstate", sync);
  window.addEventListener("hashchange", sync);
  window.addEventListener(changed, sync);
  return () => {
    window.removeEventListener("popstate", sync);
    window.removeEventListener("hashchange", sync);
    window.removeEventListener(changed, sync);
  };
}

export function navigate(to, { replace = false, state } = {}) {
  // Notification targets can come from the server. Only handle local pages.
  let url;
  try {
    url = new URL(to, window.location.href);
  } catch {
    return;
  }
  if (url.protocol !== window.location.protocol || url.origin !== window.location.origin ||
      url.username || url.password || (url.href === window.location.href && state === undefined)) return;
  if (replace) window.history.replaceState(state === undefined ? window.history.state : state, "", url);
  else window.history.pushState(state ?? null, "", url);
  window.dispatchEvent(new Event(changed));
}
