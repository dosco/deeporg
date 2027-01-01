// Fail closed on missing or repeated local times at a clock change.
export function localTime(value) {
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return null;
  const wallTime = (instant) => {
    const shifted = new Date(instant.getTime() - instant.getTimezoneOffset() * 60000);
    return shifted.toISOString().slice(0, 16);
  };
  if (wallTime(date) !== value) return null;
  const day = 86400000;
  const offset = date.getTimezoneOffset();
  const offsets = [new Date(date.getTime() - day).getTimezoneOffset(), new Date(date.getTime() + day).getTimezoneOffset()];
  if (offsets.some((other) => other !== offset && wallTime(new Date(date.getTime() + (other - offset) * 60000)) === value)) return null;
  return date.getTime() / 1000;
}
