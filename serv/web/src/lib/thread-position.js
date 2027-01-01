// Store only a sequence and pixel offset. Identity includes the account
// and access revision so a position cannot carry over to another grant.
export function threadPositionKey(identity, thread) {
  return thread ? "graphjin-thread-position:" + JSON.stringify([identity, thread]) : "";
}

export function readThreadPosition(key) {
  if (!key) return null;
  try {
    const value = JSON.parse(localStorage.getItem(key));
    return Number.isSafeInteger(value?.seq) && value.seq > 0 && Number.isFinite(value.offset) ? value : null;
  } catch {
    return null;
  }
}

export function saveThreadPosition(key, position) {
  if (!key) return;
  try {
    if (position) localStorage.setItem(key, JSON.stringify(position));
    else localStorage.removeItem(key);
  } catch {
    // Storage can be unavailable in a private or embedded browser.
  }
}
