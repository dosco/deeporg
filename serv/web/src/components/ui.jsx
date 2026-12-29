import React from "react";
import { Select } from "@/components/ui/select";
import { useLocation } from "@/app/router";
import { CircleAlert, CircleCheck, CircleDashed, CircleX, Search, Sparkle, TriangleAlert } from "@/components/icons";

import { routeDefinition } from "@/app/workspaces";
import { cn } from "@/lib/utils";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";

export const cx = cn;

// PageHeader takes its icon and colour from the view at the current address,
// so it matches the rail without each page repeating them. Pages rendered
// alone (in tests) have no router and get a plain header.
export function PageHeader({ eyebrow, title, description, actions, icon, tone }) {
  const route = routeDefinition(useLocation()?.pathname || "");
  const Icon = icon || route.icon;
  return (
    <div data-tone={tone || route.tone} className="flex min-w-0 flex-wrap items-center justify-between gap-4">
      <div className="flex min-w-0 items-center gap-3 sm:gap-4">
        {Icon && (
          <span aria-hidden="true" className="ring-icon size-12 md:size-14">
            <Icon className="size-5 md:size-6" strokeWidth={1.6} />
          </span>
        )}
        <div className="grid min-w-0 gap-1 [overflow-wrap:anywhere]">
          {eyebrow && <p className="hud-label text-[var(--tone,var(--brand))]">{eyebrow}</p>}
          <h1 className="font-display text-[2.125rem] leading-[1.05] md:text-[2.75rem]">{title}</h1>
          {description && <p className="max-w-3xl text-[0.9375rem] leading-6 text-muted-foreground">{description}</p>}
        </div>
      </div>
      {actions && <div className="flex min-w-0 flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

// The page supplies the gap around open lists. Titled sections own exactly
// one inset, with the icon, title and action sharing the first row.
export function Panel({ title, titleId, description, kicker, children, action, className, icon: Icon, tone }) {
  const Surface = title ? Card : "section";
  return (
    <Surface aria-labelledby={titleId} data-tone={tone} className={cx("min-w-0", className)}>
      {(title || action) && (
        <header className="mb-4 flex flex-wrap items-center justify-between gap-3">
          <div className="flex min-w-0 items-center gap-3">
            {Icon && <span aria-hidden="true" className="ring-icon size-11"><Icon className="size-[1.125rem]" strokeWidth={1.75} /></span>}
            <div className="min-w-0 [overflow-wrap:anywhere]">
              {title && <h2 id={titleId} className="font-display text-[1.5rem] leading-tight">{title}</h2>}
              {kicker && <p className="mt-1 hud-label text-[var(--tone,var(--brand))]">{kicker}</p>}
              {description && <p className="mt-1 font-mono text-xs leading-5 tracking-[0.02em] text-[var(--tone,var(--brand))]">{description}</p>}
            </div>
          </div>
          {action && <div className="min-w-0 max-w-full">{action}</div>}
        </header>
      )}
      {children}
    </Surface>
  );
}

const metricTones = {
  good: { text: "text-success", tone: "teal", icon: CircleCheck },
  warn: { text: "text-warning", tone: "amber", icon: TriangleAlert },
  bad: { text: "text-destructive", tone: "warm", icon: CircleX },
  neutral: { text: "text-muted-foreground", tone: "blue", icon: null },
};

// Metric is a figure with its name set small beside it, as "4 known
// vulnerabilities" reads: the number first, then what it counts.
export function Metric({ label, value, detail, tone = "neutral", icon, className }) {
  const look = metricTones[tone] || metricTones.neutral;
  const Icon = icon || look.icon;
  // A phrase ("1 hour ago") is set smaller than a figure so it keeps its label.
  const long = String(value ?? 0).length > 7;
  return (
    <div data-tone={look.tone} className={cx("flex min-w-0 flex-col gap-1", className)}>
      <div className="flex min-w-0 flex-col items-start gap-x-3 gap-y-1 sm:flex-row sm:flex-wrap sm:items-center">
        <strong className={cx("min-w-0 break-words font-display font-light tabular-nums", long ? "text-[1.625rem] sm:text-[1.875rem]" : "text-[2.25rem] sm:text-[2.75rem]")}>{value ?? 0}</strong>
        <span className={cx("hud-label inline-flex max-w-full items-center gap-1 leading-[1.35] sm:max-w-[9rem]", look.text)}>
          {Icon && <Icon aria-hidden="true" className="size-3.5 shrink-0 text-[var(--tone)]" />}
          {label}
        </span>
      </div>
      {detail && <small className="break-words text-xs leading-5 text-muted-foreground">{detail}</small>}
    </div>
  );
}

export function StatusPill({ status, severity }) {
  const normalized = (status || severity || "unknown").toLowerCase();
  const tone =
    normalized === "ready" || normalized === "ok" || normalized === "info" ||
    normalized === "verified" || normalized === "passed" || normalized === "approved" ||
    normalized === "closed" || normalized === "active"
      ? "good"
      : normalized === "degraded" || normalized === "warn" || normalized === "warning" ||
        normalized === "verifying" || normalized === "pending" || normalized === "paused" ||
        normalized === "stopped" || normalized === "needs improvement" || normalized === "medium"
        ? "warn"
      : normalized === "failed" || normalized === "error" || normalized === "critical" || normalized === "high"
        ? "bad"
        : "neutral";
  const variant = tone === "good" ? "success" : tone === "warn" ? "warning" : tone === "bad" ? "destructive" : "muted";
  const Icon = tone === "good" ? CircleCheck : tone === "warn" ? CircleAlert : tone === "bad" ? CircleX : CircleDashed;
  return (
    <Badge variant={variant}>
      <Icon aria-hidden="true" />
      {status || severity || "unknown"}
    </Badge>
  );
}

export function LoadingState({ label = "Loading" }) {
  return (
    <div className="flex min-h-32 items-center justify-center gap-2.5 p-6 text-sm text-muted-foreground">
      <Spinner aria-hidden="true" className="size-5 text-amber" />
      <span className="font-mono text-xs uppercase tracking-[0.1em]">{label}</span>
    </div>
  );
}

// EmptyState says there is nothing here and, when there is one, what to do
// next. Its icon defaults to the view's own.
export function EmptyState({ title = "Nothing here", message, children, icon, tone }) {
  const route = routeDefinition(useLocation()?.pathname || "");
  const Icon = icon || route.icon || Sparkle;
  return (
    <div data-tone={tone || (icon ? undefined : route.tone)} className="flex flex-col items-center gap-3 py-6 text-center text-sm">
      <span aria-hidden="true" className="relative grid size-14 place-items-center text-[var(--tone,var(--brand))]">
        <span className="dashed-ring absolute inset-0 border-[1.5px] opacity-60" />
        <Icon className="size-5" strokeWidth={1.6} />
      </span>
      <div className="grid max-w-md gap-1">
        <strong className="font-display text-lg font-normal text-heading">{title}</strong>
        {message && <p className="leading-6 text-muted-foreground">{message}</p>}
      </div>
      {children ? <div className="mt-1 grid w-full max-w-xl justify-items-center">{children}</div> : null}
    </div>
  );
}

// SearchField leads a filterable list.
export function SearchField({ className, compact, ...props }) {
  return (
    <div className={cx("relative min-w-0", className)}>
      <Search aria-hidden="true" className="pointer-events-none absolute start-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
      <Input type="search" compact={compact} className="ps-9" {...props} />
    </div>
  );
}

// Long filter lists leave room for the results on phones.
export function FilterChips({ label, value, options, onChange, className }) {
  const compact = options.length > 4;
  return (
    <div role="group" aria-label={label} className={cx("flex flex-wrap gap-1", className)}>
      {compact && (
        <Select aria-label={label} value={value} onChange={event => onChange(event.target.value)} className="w-full sm:hidden [&>select]:h-(--target)">
          {options.map(option => (
            <option key={option.value} value={option.value}>
              {option.value === "all" ? "All kinds" : option.label}{option.count != null && ` (${option.count})`}
            </option>
          ))}
        </Select>
      )}
      {options.map((option) => {
        const active = option.value === value;
        return (
          <button
            key={option.value}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(option.value)}
            className={cx("ui-filter", compact && "max-sm:hidden")}
          >
            {option.label}
            {option.count != null && <span className={cx("font-mono text-[0.6875rem] tabular-nums", active ? "opacity-70" : "opacity-80")}>{option.count}</span>}
          </button>
        );
      })}
    </div>
  );
}

export function ErrorState({ title = "Unavailable", message }) {
  return (
    <Alert variant="destructive">
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{message}</AlertDescription>
    </Alert>
  );
}

export function PermissionState({ title = "No access", message }) {
  return (
    <Alert variant="warning">
      <AlertTitle>{title}</AlertTitle>
      <AlertDescription>{message}</AlertDescription>
    </Alert>
  );
}

export function DataErrorState({
  error,
  permissionMessage = "Your role can't see this.",
  unavailableMessage = "Couldn't reach the server.",
  queryMessage,
}) {
  if (error?.kind === "auth") {
    return <PermissionState message={permissionMessage} />;
  }
  if (error?.kind === "unavailable") {
    return <ErrorState title="Unavailable" message={unavailableMessage} />;
  }
  return <ErrorState title={error?.kind === "graphql" ? "Query failed" : "Unavailable"} message={queryMessage || error?.message || unavailableMessage} />;
}
