import React from "react";
import { useInRouterContext, useLocation } from "react-router-dom";
import { CircleAlert, CircleCheck, CircleDashed, CircleX, Sparkle, TriangleAlert } from "lucide-react";

import { routeDefinition } from "@/app/workspaces";
import { cn } from "@/lib/utils";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Spinner } from "@/components/ui/spinner";

export const cx = cn;

// PageHeader takes its icon and colour from the view at the current address,
// so it matches the rail without each page repeating them. Pages rendered
// alone (in tests) have no router and get a plain header.
export function PageHeader({ eyebrow, title, description, actions, icon, tone }) {
  const inRouter = useInRouterContext();
  return inRouter
    ? <RoutedPageHeader eyebrow={eyebrow} title={title} description={description} actions={actions} icon={icon} tone={tone} />
    : <PageHeaderView eyebrow={eyebrow} title={title} description={description} actions={actions} icon={icon} tone={tone} />;
}

function RoutedPageHeader(props) {
  const route = routeDefinition(useLocation().pathname);
  return <PageHeaderView {...props} icon={props.icon || route?.icon} tone={props.tone || route?.tone} />;
}

function PageHeaderView({ eyebrow, title, description, actions, icon: Icon, tone }) {
  return (
    <div data-tone={tone} className="flex flex-col gap-4 md:flex-row md:items-end md:justify-between">
      <div className="flex min-w-0 items-center gap-4 md:gap-5">
        {Icon && (
          <span aria-hidden="true" className="ring-icon size-12 md:size-14">
            <Icon className="size-5 md:size-6" strokeWidth={1.6} />
          </span>
        )}
        <div className="grid min-w-0 gap-1">
          {eyebrow && <p className="hud-label text-[var(--tone,var(--brand))]">{eyebrow}</p>}
          <h1 className="font-display text-[2.125rem] leading-[1.05] md:text-[2.75rem]">{title}</h1>
          {description && <p className="max-w-3xl text-[0.9375rem] leading-6 text-muted-foreground">{description}</p>}
        </div>
      </div>
      {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
    </div>
  );
}

// A titled panel is one unit, so it sits on a soft card. An untitled panel is
// the page's own list or table and stays on the open canvas. Cards never nest.
// A card with an icon shows it in a ring above the title, and a kicker under
// the title (mono, in the card's colour) carries one fact about what is inside.
export function Panel({ title, description, kicker, children, action, className, contentClassName, icon: Icon, tone }) {
  const card = Boolean(title);
  return (
    <section data-tone={tone} className={cx("min-w-0", card && "soft-card px-5 pb-3 pt-5 sm:px-6 sm:pt-6", className)}>
      {(title || action) && (
        <header className="grid gap-4 pb-1">
          {Icon && (
            <div className="flex items-start justify-between gap-3">
              <span aria-hidden="true" className="ring-icon size-11"><Icon className="size-[1.125rem]" strokeWidth={1.75} /></span>
              {action}
            </div>
          )}
          <div className="flex flex-col gap-3 sm:flex-row sm:items-end sm:justify-between">
            <div className="min-w-0">
              {title && <h2 className="font-display text-[1.5rem] leading-tight">{title}</h2>}
              {kicker && <p className="mt-1.5 hud-label text-[var(--tone,var(--brand))]">{kicker}</p>}
              {description && <p className="mt-1 font-mono text-xs leading-5 tracking-[0.02em] text-[var(--tone,var(--brand))]">{description}</p>}
            </div>
            {!Icon && action}
          </div>
        </header>
      )}
      <div className={cx("py-3", !(title || action) && "py-4", contentClassName)}>{children}</div>
    </section>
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
    <div data-tone={look.tone} className={cx("flex min-w-0 flex-col gap-2 py-3", className)}>
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1.5">
        <strong className={cx("min-w-0 break-words font-display font-light leading-none tabular-nums", long ? "text-[1.625rem] sm:text-[1.875rem]" : "text-[2.25rem] sm:text-[2.75rem]")}>{value ?? 0}</strong>
        <span className={cx("hud-label grid max-w-[9rem] gap-1 leading-[1.35]", look.text)}>
          {Icon && <Icon aria-hidden="true" className="size-3.5 shrink-0 text-[var(--tone)]" />}
          {label}
        </span>
      </div>
      {detail && <small className="truncate text-xs leading-5 text-muted-foreground">{detail}</small>}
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
export function EmptyState(props) {
  const inRouter = useInRouterContext();
  return inRouter && !props.icon ? <RoutedEmptyState {...props} /> : <EmptyStateView {...props} />;
}

function RoutedEmptyState(props) {
  const route = routeDefinition(useLocation().pathname);
  return <EmptyStateView {...props} icon={route?.icon} />;
}

function EmptyStateView({ title = "Nothing here", message, children, icon, tone }) {
  return (
    <div data-tone={tone} className="flex items-start gap-3.5 py-5 text-sm">
      <span aria-hidden="true" className="ring-icon size-9">
        {React.createElement(icon || Sparkle, { className: "size-4", strokeWidth: 1.75 })}
      </span>
      <div className="min-w-0 max-w-xl">
        <strong className="font-bold text-foreground">{title}</strong>
        {message && <p className="mt-0.5 leading-6 text-muted-foreground">{message}</p>}
        {children ? <div className="mt-3">{children}</div> : null}
      </div>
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
