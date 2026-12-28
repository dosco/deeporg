// Component defaults live below Tailwind utilities in the CSS cascade.
export function cn(...classes) {
  return classes.filter(Boolean).join(" ");
}
