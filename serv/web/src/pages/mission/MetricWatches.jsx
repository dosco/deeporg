import { Card } from "@/components/ui/card";
import React from "react";
import { WorkMetric } from "../WorkMetric";
import { LinkedReviews } from "../Reviews";
import { RoutineTeamDelivery } from "../RoutineTeamDelivery";
import { useConsole } from "@/components/Layout/console-context";
import { useMutation, useQuery, useQueryClient } from "@/lib/query";
import { Link } from "@/app/router";
import { Plus, Radar, TrendingDown, TrendingUp } from "@/components/icons";

import { listProfiles } from "../../services/agent";
import { deleteWatch, loadMetricWatch, metricWatchHistory, undoMetricWatch, previewQuery, saveMetricWatch, setWatchEnabled } from "../../services/mission";
import { parseJSON, relativeTime } from "../../services/graphql";
import { DataErrorState } from "../../components/ui";
import { Badge } from "@/components/ui/badge";
import { Button, RowButton } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";

// Metric watches check a number from an aggregate query on a schedule and fire
// when it crosses a threshold. The database computes the number; these
// components show and edit the definition and the state the server keeps.

const OP_LABELS = {
  gt: ">",
  gte: "≥",
  lt: "<",
  lte: "≤",
  eq: "=",
  ne: "≠",
  changed: "changes",
  change_pct: "moves by ≥",
};

const CADENCES = [
  { label: "Every 5 minutes", cron: "*/5 * * * *" },
  { label: "Every 15 minutes", cron: "*/15 * * * *" },
  { label: "Every hour", cron: "0 * * * *" },
  { label: "Every day at 9:00", cron: "0 9 * * *" },
  { label: "Weekdays at 9:00", cron: "0 9 * * 1-5" },
];

export function isMetricWatch(watch) {
  return Boolean(metricOf(watch)) || deliveryOf(watch).kind === "document";
}

function metricOf(watch) {
  const metric = typeof watch?.metric === "string" ? parseJSON(watch.metric) : watch?.metric;
  return metric && metric.path ? metric : null;
}

function stateOf(watch) {
  const state = typeof watch?.metric_state === "string" ? parseJSON(watch.metric_state) : watch?.metric_state;
  return state || {};
}

function scheduleOf(watch) {
  return (typeof watch?.schedule === "string" ? parseJSON(watch.schedule) : watch?.schedule) || {};
}

function deliveryOf(watch) {
  return (typeof watch?.delivery_json === "string" ? parseJSON(watch.delivery_json) : watch?.delivery_json) || {};
}

export function conditionLabel(metric) {
  if (!metric) {
    return "";
  }
  const subject = metric.key ? `${metric.value} per ${metric.key}` : metric.path.split(".").pop();
  if (metric.op === "report") return "Scheduled report";
  const op = OP_LABELS[metric.op] || metric.op;
  if (metric.op === "changed") {
    return `${subject} changes`;
  }
  return `${subject} ${op} ${metric.threshold}${metric.op === "change_pct" ? "%" : ""}`;
}

export function cadenceLabel(cron) {
  return CADENCES.find((item) => item.cron === cron)?.label || (cron ? `cron ${cron}` : "");
}

function formatNumber(value) {
  if (typeof value === "number") {
    return Number.isInteger(value) ? value.toLocaleString() : value.toLocaleString(undefined, { maximumFractionDigits: 2 });
  }
  if (value === undefined || value === null) {
    return "—";
  }
  return String(value);
}

// metricEventSummary turns a fired metric event into one readable line.
export function metricEventSummary(data, watch) {
  if (!data || data.kind !== "metric") {
    return "";
  }
  const metric = data.metric || metricOf(watch);
  if (Array.isArray(data.crossings)) {
    const keys = data.crossings.map((c) => `${c.key} ${formatNumber(c.value)}`).join(", ");
    return `${keys} · ${conditionLabel(metric)}`;
  }
  const previous = data.previous !== undefined ? ` (was ${formatNumber(data.previous)})` : "";
  return `${formatNumber(data.value)}${previous} · ${conditionLabel(metric)}`;
}

// HistoryBars draws the recent readings as bars, oldest on the left. The
// older half is pale and the newer half solid, and a dashed line marks the
// threshold when there is one.
function HistoryBars({ points, threshold, className }) {
  const readings = (points || []).filter((p) => typeof p?.value === "number").slice(-24);
  if (readings.length < 2) {
    return <div className={cn("flex h-24 items-end text-xs text-muted-foreground", className)}>History starts with the next checks.</div>;
  }
  const values = readings.map((p) => p.value);
  const hasThreshold = typeof threshold === "number";
  const top = Math.max(...values, hasThreshold ? threshold : -Infinity) || 1;
  const bottom = Math.min(0, ...values);
  const span = top - bottom || 1;
  const height = (v) => `${Math.max(4, ((v - bottom) / span) * 100)}%`;
  const firstAt = readings[0].at ? relativeTime(readings[0].at) : "";
  return (
    <div className={cn("grid gap-2", className)}>
      <div className="relative flex h-24 items-end gap-[3px]" role="img" aria-label="Recent readings">
        {hasThreshold && (
          <span aria-hidden="true" className="absolute inset-x-0 border-t border-dashed border-warning/70" style={{ bottom: height(threshold) }} />
        )}
        {readings.map((point, index) => (
          <span
            key={`${point.at || index}-${index}`}
            title={`${formatNumber(point.value)}${point.at ? ` · ${relativeTime(point.at)}` : ""}`}
            className={cn(
              "min-w-0 flex-1 rounded-[3px]",
              hasThreshold && point.value > threshold
                ? (index < readings.length / 2 ? "bg-warning/40" : "bg-warning")
                : (index < readings.length / 2 ? "bg-[color-mix(in_srgb,var(--tone)_32%,transparent)]" : "bg-[var(--tone)]")
            )}
            style={{ height: height(point.value) }}
          />
        ))}
      </div>
      <div className="flex justify-between text-xs text-muted-foreground">
        <span>{firstAt}</span>
        <span>Current</span>
      </div>
    </div>
  );
}

// trendOf is the change from the first reading in the history to the last.
function trendOf(points) {
  const values = (points || []).map((p) => p?.value).filter((v) => typeof v === "number");
  if (values.length < 2 || values[0] === 0) return null;
  return (values[values.length - 1] - values[0]) / Math.abs(values[0]);
}

function MetricWatchCard({ reviews, watch, profiles, onEdit, onChanged }) {
  const { bootstrap } = useConsole();
  const metric = metricOf(watch);
  const state = stateOf(watch);
  const schedule = scheduleOf(watch);
  const delivery = deliveryOf(watch);
  const toggle = useMutation({ mutationFn: () => setWatchEnabled(watch.id, !watch.enabled), onSuccess: onChanged });
  const remove = useMutation({ mutationFn: () => deleteWatch(watch.id), onSuccess: onChanged });
  const breached = Boolean(state.breached);
  const documentReport = delivery.kind === "document";
  const report = documentReport || metric?.op === "report";
  const evidence = typeof watch.evidence_json === "string" ? parseJSON(watch.evidence_json) : watch.evidence_json;
  const viewer = bootstrap?.identity?.user_ref;
  const canEdit = !report && watch.edit_revision && (!bootstrap?.manage || viewer === watch.owner_ref);
  // The normal watch list is owner-scoped. Admins can also see other
  // people's watches, so their query includes the owner reference.
  const teamDelivery = report && bootstrap?.routine_team_delivery && evidence?.routine_setup_review &&
    (!bootstrap.manage || viewer === watch.owner_ref);
  const groups = state.groups ? Object.entries(state.groups) : [];
  const trend = groups.length ? null : trendOf(state.history);
  const TrendIcon = trend != null && trend < 0 ? TrendingDown : TrendingUp;

  return (
    <Card as="article" id={"watch-" + watch.id} data-tone={breached ? "amber" : "blue"} className="flex flex-col gap-4">
      <header className="flex items-start justify-between gap-3">
        <span aria-hidden="true" className="ring-icon size-11"><Radar className="size-[1.125rem]" strokeWidth={1.75} /></span>
        {!watch.enabled ? (
          <Badge variant="muted">Paused</Badge>
        ) : report ? (
          <Badge variant="success">Scheduled</Badge>
        ) : breached ? (
          <Badge variant="warning">Over threshold</Badge>
        ) : (
          <Badge variant="success">OK</Badge>
        )}
      </header>

      <div className="min-w-0">
        {!canEdit ? <h3 className="break-words font-display text-[1.375rem] leading-tight">{watch.name}</h3> :
        <Button type="button" size="inline" variant="ghost" className="block truncate font-display text-[1.375rem] leading-tight hover:underline" onClick={() => onEdit(watch)}>
          {watch.name}
        </Button>}
        <p className="mt-1.5 hud-label text-[var(--tone)]">
          {documentReport ? "Saved document · " + cadenceLabel(schedule.cron) : conditionLabel(metric)} · {report ? schedule.timezone : cadenceLabel(schedule.cron)}
        </p>
        {report && watch.enabled && watch.next_fire_at && <p className="mt-1 text-xs text-muted-foreground">
          Next report <time dateTime={watch.next_fire_at}>{new Date(watch.next_fire_at).toLocaleString()}</time>
        </p>}
      </div>

      <LinkedReviews reviews={reviews} watchID={watch.id} />
      {!report && <WorkMetric watch={watch} reviews={reviews} />}
      {documentReport ? (
        <p className="text-sm">Revision {delivery.report.revision} · Each run saves a report with the original dates and filters. Manage recipients on the saved report.</p>
      ) : groups.length ? (
        <div className="grid gap-1 text-sm">
          {groups.slice(0, 6).map(([key, value]) => (
            <div key={key} className="flex items-center justify-between gap-3">
              <span className="truncate text-muted-foreground">{key}</span>
              <span className={cn("font-mono tabular-nums", value.breached && "font-semibold text-warning")}>{formatNumber(value.value)}</span>
            </div>
          ))}
          {groups.length > 6 && <span className="text-xs text-muted-foreground">+{groups.length - 6} more groups</span>}
        </div>
      ) : (
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <span className={cn("font-display text-[2.75rem] font-light leading-none tabular-nums", breached && "text-warning")}>{formatNumber(state.last_value)}</span>
            {!report && metric.op !== "changed" && <span className="hud-label max-w-[7rem] leading-[1.35]">threshold {formatNumber(metric.threshold)}</span>}
          </div>
          {trend != null && Number.isFinite(trend) && (
            <span className="flex items-center gap-1 font-mono text-xs text-[var(--tone)]">
              <TrendIcon aria-hidden="true" className="size-3.5" />
              {trend > 0 ? "+" : ""}{Math.round(trend * 100)}%
            </span>
          )}
        </div>
      )}

      {!documentReport && <HistoryBars points={state.history} threshold={groups.length ? undefined : typeof metric?.threshold === "number" ? metric.threshold : undefined} />}

      {(state.last_error || watch.last_error) && (
        <p className="truncate text-xs text-destructive" title={state.last_error || watch.last_error}>{state.last_error || watch.last_error}</p>
      )}

      <footer className="mt-auto flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
        <span>{documentReport ? (watch.last_fired_at ? `Last run ${relativeTime(watch.last_fired_at)}` : "Waiting for first run") :
          state.last_checked_at ? `Checked ${relativeTime(state.last_checked_at)}` : "Not checked yet"}</span>
        <div className="flex items-center gap-1">
          {teamDelivery && <RoutineTeamDelivery watch={watch} viewer={viewer} account={bootstrap?.account?.id} />}
          {(delivery.kind === "agent" || documentReport) && watch.last_fired_at && (
            <Button as={Link} size="sm" variant="ghost" title="Open the thread the agent answers in" to={`/user/agent?thread=${encodeURIComponent(watch.routine_thread_id || delivery.thread_id || "")}`}>
              {report ? "Open reports" : profiles.find((p) => p.id === delivery.profile)?.name || "Agent"}
            </Button>
          )}
          <Button type="button" size="sm" variant="ghost" disabled={toggle.isPending} onClick={() => toggle.mutate()}>
            {watch.enabled ? "Pause" : "Resume"}
          </Button>
          <Button
            type="button"
            size="sm"
            variant="ghost"
            disabled={remove.isPending}
            onClick={() => window.confirm(`Delete the watch "${watch.name}"?`) && remove.mutate()}
          >
            Delete
          </Button>
        </div>
      </footer>
      {(toggle.error || remove.error) && <DataErrorState error={toggle.error || remove.error} queryMessage="Couldn't change this watch." />}
    </Card>
  );
}

// NewWatchCard invites a new metric watch: a dashed ring where a watch's
// icon would be, and what a watch does.
function NewWatchCard({ onNew }) {
  return (
    <Card as="article" data-tone="blue" className="flex flex-col gap-4">
      <span aria-hidden="true" className="dashed-ring size-11 text-[var(--tone)]"><Plus className="size-[1.125rem]" strokeWidth={1.75} /></span>
      <div>
        <h3 className="font-display text-[1.375rem] leading-tight">Watch a number</h3>
        <p className="mt-1.5 hud-label text-[var(--tone)]">Count, sum or average</p>
      </div>
      <p className="text-sm leading-6 text-muted-foreground">
        Get told when a count, sum or average crosses a line. Or ask the agent: "tell me when open tickets go above 20".
      </p>
      <div className="mt-auto">
        <Button type="button" size="sm" onClick={onNew}>
          <Plus aria-hidden="true" />
          New metric watch
        </Button>
      </div>
    </Card>
  );
}

export function MetricWatchGrid({ reviews, watches, identityKey }) {
  const queryClient = useQueryClient();
  const [editing, setEditing] = React.useState(null);
  const refresh = () => queryClient.invalidateQueries({ queryKey: ["mission", "watches", identityKey] });
  const metricWatches = watches.filter(isMetricWatch);
  // Agents are optional: without threads or a signed-in user the list is empty.
  const profilesQuery = useQuery({ queryKey: ["agent-profiles", identityKey], queryFn: listProfiles, retry: false });
  const profiles = profilesQuery.data || [];

  return (
    <div className="grid gap-3">
      <h2 className="font-display text-[1.5rem] leading-tight">Metric watches</h2>
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {metricWatches.map((watch) => (
          <MetricWatchCard reviews={reviews} key={watch.id} watch={watch} profiles={profiles} onEdit={setEditing} onChanged={refresh} />
        ))}
        <NewWatchCard onNew={() => setEditing({})} />
      </div>
      <MetricWatchEditor key={JSON.stringify([identityKey, editing?.id])} watch={editing} profiles={profiles} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); refresh(); }} />
    </div>
  );
}

// numericPaths lists every number in a query result as a metric path, plus
// lists of rows that have both a text and a number column (grouped metrics).
export function numericPaths(data, prefix = "", out = []) {
  if (Array.isArray(data)) {
    data.slice(0, 1).forEach((item, i) => numericPaths(item, prefix ? `${prefix}.${i}` : String(i), out));
    if (data.length > 1 && data[0] && typeof data[0] === "object" && !Array.isArray(data[0])) {
      const keys = Object.entries(data[0]);
      const group = keys.find(([, v]) => typeof v === "string");
      const nums = keys.filter(([, v]) => typeof v === "number");
      nums.forEach(([value]) => out.push({ path: prefix, key: group?.[0], value, sample: `${data.length} groups` }));
    }
    return out;
  }
  if (data && typeof data === "object") {
    for (const [key, value] of Object.entries(data)) {
      numericPaths(value, prefix ? `${prefix}.${key}` : key, out);
    }
    return out;
  }
  if (typeof data === "number" || (typeof data === "string" && data.trim() !== "" && !Number.isNaN(Number(data)))) {
    out.push({ path: prefix, sample: data });
  }
  return out;
}

const blankForm = {
  name: "",
  query: "",
  path: "",
  key: "",
  value: "",
  op: "gt",
  threshold: "",
  cron: "*/15 * * * *",
  timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC",
  prompt: "",
  profile: "",
};

function formFromWatch(watch) {
  if (!watch || !watch.id) {
    return { ...blankForm };
  }
  const metric = metricOf(watch) || {};
  const schedule = scheduleOf(watch);
  const delivery = deliveryOf(watch);
  return {
    id: watch.id,
    editRevision: watch.edit_revision,
    mergeFrom: watch.definition_revision,
    name: watch.name,
    query: watch.query || "",
    path: metric.path || "",
    key: metric.key || "",
    value: metric.value || "",
    op: metric.op || "gt",
    threshold: metric.threshold ?? "",
    cron: schedule.cron || blankForm.cron,
    timezone: schedule.timezone || blankForm.timezone,
    prompt: delivery.kind === "agent" ? delivery.prompt || "" : "",
    profile: delivery.kind === "agent" ? delivery.profile || "" : "",
  };
}

function MetricHistory({ form, onSaved, dirty }) {
  const [open, setOpen] = React.useState(false);
  const [confirm, setConfirm] = React.useState(false);
  const history = useMutation({ mutationFn: () => metricWatchHistory(form.id) });
  const undo = useMutation({ mutationFn: () => undoMetricWatch(form.id, history.data), onSuccess: onSaved });
  const current = history.data?.edit_revision === form.editRevision;
  return <section className="mt-3 grid min-w-0 gap-2 text-sm">
    <Button type="button" size="sm" variant="outline" className="justify-self-start" aria-expanded={open}
      onClick={() => { if (!open) history.mutate(); setOpen(!open); setConfirm(false); }}>Edit history</Button>
    {open && <>
      {history.isPending && <span role="status">Loading changes…</span>}
      {history.error && <DataErrorState error={history.error} queryMessage="Couldn't load history." />}
      {history.data?.edits?.length === 0 && <p>No recorded edits yet.</p>}
      {history.data?.edits?.map((edit, i) => <details key={i} className="min-w-0 border-b py-2">
        <summary className="cursor-pointer">{edit.fields.map(f => f.replace("_text", "")).join(", ")} · {new Date(edit.at).toLocaleString()}</summary>
        {edit.fields.map(f => <div key={f} className="my-2 min-w-0">
          <strong>{f.replace("_text", "")}</strong>
          {f in edit.before ? <><pre className="whitespace-pre-wrap break-all text-muted-foreground">Before · {edit.before[f]}</pre>
            <pre className="whitespace-pre-wrap break-all">After · {edit.after[f]}</pre></> : <p>Private values hidden.</p>}
        </div>)}
      </details>)}
      {history.data?.can_undo && (!current || dirty ?
        <p>{dirty ? "Save or discard your draft before undoing an edit." : "Reopen this watch to review its latest edit."}</p> :
        <div className="flex flex-wrap items-center gap-2">
          {confirm && <p>Restore the previous definition as a new edit?</p>}
          <Button size="sm" type="button" variant="outline" disabled={undo.isPending}
            onClick={() => confirm ? undo.mutate() : setConfirm(true)}>{confirm ? "Restore previous definition" : "Undo latest edit"}</Button>
          {confirm && <Button size="sm" type="button" variant="ghost" onClick={() => setConfirm(false)}>Keep current</Button>}
        </div>)}
      {undo.error && <DataErrorState error={undo.error} queryMessage="Couldn't undo this edit. Reopen the watch and try again." />}
    </>}
  </section>;
}

function MetricWatchEditor({ watch, profiles, onClose, onSaved }) {
  const [form, setForm] = React.useState(blankForm);
  const [base, setBase] = React.useState(blankForm);
  const different = (...keys) => keys.some(k => String(form[k]) !== String(base[k]));
  const changed = [
    different("query") && "query",
    different("cron", "timezone") && "schedule",
    different("op", "path", "threshold", "key", "value") && "metric",
    different("prompt", "profile") && "delivery_json",
  ].filter(Boolean);
  const [preview, setPreview] = React.useState(null);
  React.useEffect(() => {
    setBase(formFromWatch(watch));
    setForm(formFromWatch(watch));
    setPreview(null);
  }, [watch]);
  const set = (field) => (event) => setForm((prev) => ({ ...prev, [field]: event.target.value }));

  const run = useMutation({ mutationFn: () => previewQuery(form.query), onSuccess: setPreview });
  const save = useMutation({
    mutationFn: () => {
      const metric = { path: form.path.trim(), op: form.op };
      if (form.key) {
        metric.key = form.key;
        metric.value = form.value;
      }
      if (form.op !== "changed") {
        const n = Number(form.threshold);
        metric.threshold = form.op === "eq" || form.op === "ne" ? (Number.isNaN(n) ? form.threshold : n) : n;
      }
      return saveMetricWatch({
        id: form.id,
        editRevision: form.editRevision,
        mergeFrom: form.mergeFrom, changed,
        name: form.name.trim(),
        query: form.query.trim(),
        schedule: { cron: form.cron.trim(), timezone: form.timezone.trim() || "UTC" },
        metric,
        prompt: form.prompt,
        profile: form.profile,
      });
    },
    onSuccess: onSaved,
  });
  const reload = useMutation({
    mutationFn: () => loadMetricWatch(form.id),
    onSuccess: (latest) => {
      setBase(formFromWatch(latest));
      setForm(formFromWatch(latest));
      setPreview(null);
      save.reset();
    },
  });
  const conflict = save.error?.errors?.some(error => error.extensions?.code === "PRECONDITION_FAILED");
  const candidates = preview ? numericPaths(preview) : [];
  const canSave = !conflict && (!form.id || changed.length > 0) && (!form.id || form.editRevision) && form.name.trim() && form.query.trim() && form.path.trim() && (form.op === "changed" || String(form.threshold).trim() !== "");
  const cadencePreset = CADENCES.some((c) => c.cron === form.cron) ? form.cron : "custom";

  return (
    <Sheet open={Boolean(watch)} onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="w-[calc(100vw-1.5rem)] overflow-y-auto sm:max-w-xl">
        <SheetHeader>
          <SheetTitle>{form.id ? "Edit metric watch" : "New metric watch"}</SheetTitle>
          <SheetDescription>
            Runs a query on a schedule and fires when the number crosses the line.
          </SheetDescription>
        </SheetHeader>
        {form.id && <MetricHistory key={form.editRevision} form={form} onSaved={onSaved} dirty={changed.length > 0} />}
        <form
          className="mt-5 grid gap-4"
          onSubmit={(event) => {
            event.preventDefault();
            if (canSave && !save.isPending) {
              save.mutate();
            }
          }}
        >
          <Field label="Name">
            <Input value={form.name} onChange={set("name")} placeholder="open_tickets_over_20" disabled={Boolean(form.id)} required />
          </Field>
          <Field label="Query">
            <Textarea value={form.query} onChange={set("query")} rows={4} className="font-mono text-xs" placeholder={'query { orders { count_id } }'} required />
            <div className="mt-2 flex items-center gap-2">
              <Button type="button" size="sm" variant="secondary" disabled={!form.query.trim() || run.isPending} onClick={() => run.mutate()}>
                Run query
              </Button>
              {run.error && <span className="truncate text-xs text-destructive">{run.error.message}</span>}
            </div>
          </Field>
          {candidates.length > 0 && (
            <div className="grid gap-1">
              <span className="text-xs font-medium text-muted-foreground">Pick the number to watch</span>
              {candidates.map((c) => (
                <RowButton
                  key={`${c.path}:${c.value || ""}`}
                  className={cn(
                    "flex justify-between gap-3 px-3 py-1.5 text-sm text-muted-foreground hover:text-foreground",
                    form.path === c.path && (form.value || "") === (c.value || "") && "bg-accent text-foreground"
                  )}
                  onClick={() => setForm((prev) => ({ ...prev, path: c.path, key: c.key || "", value: c.value || "" }))}
                >
                  <span className="truncate font-mono text-xs">{c.value ? `${c.path} · ${c.value} per ${c.key}` : c.path}</span>
                  <span className="font-mono text-xs text-muted-foreground">{String(c.sample)}</span>
                </RowButton>
              ))}
            </div>
          )}
          <Field label="Value path" hint="Dot path to the number in the result.">
            <Input value={form.path} onChange={set("path")} className="font-mono text-xs" placeholder="orders.0.count_id" required />
          </Field>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Condition">
              <Select value={form.op} onChange={set("op")}>
                <option value="gt">is above</option>
                <option value="gte">is at or above</option>
                <option value="lt">is below</option>
                <option value="lte">is at or below</option>
                <option value="eq">equals</option>
                <option value="ne">is not</option>
                <option value="change_pct">moves by percent</option>
                <option value="changed">changes at all</option>
              </Select>
            </Field>
            {form.op !== "changed" && (
              <Field label={form.op === "change_pct" ? "Percent" : "Threshold"}>
                <Input value={form.threshold} onChange={set("threshold")} inputMode="decimal" required />
              </Field>
            )}
          </div>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Check">
              <Select
                value={cadencePreset}
                onChange={(event) => event.target.value !== "custom" && setForm((prev) => ({ ...prev, cron: event.target.value }))}
              >
                {CADENCES.map((c) => (
                  <option key={c.cron} value={c.cron}>{c.label}</option>
                ))}
                <option value="custom">Custom cron</option>
              </Select>
            </Field>
            <Field label="Time zone">
              <Input value={form.timezone} onChange={set("timezone")} />
            </Field>
          </div>
          {cadencePreset === "custom" && (
            <Field label="Cron" hint="Five fields: minute hour day-of-month month day-of-week.">
              <Input value={form.cron} onChange={set("cron")} className="font-mono text-xs" />
            </Field>
          )}
          <Field label="When it fires, ask the agent (optional)" hint="Leave empty to only notify the inbox.">
            <Textarea value={form.prompt} onChange={set("prompt")} rows={3} placeholder="Which customers are behind the spike?" />
          </Field>
          {profiles.length > 0 && (
            <Field label="Answer in">
              <Select value={form.profile} onChange={set("profile")}>
                <option value="">This watch's own thread</option>
                {profiles.map((p) => (
                  <option key={p.id} value={p.id}>{p.name}'s chat</option>
                ))}
              </Select>
            </Field>
          )}
          {conflict ? <div className="grid gap-2">
            <p role="alert">This watch changed while you were editing. Your draft is still here.</p>
            <Button type="button" variant="outline" className="justify-self-start" disabled={reload.isPending}
              onClick={() => reload.mutate()}>Discard draft and load latest</Button>
            {reload.error && <DataErrorState error={reload.error} queryMessage="Couldn't load this watch." />}
          </div> : save.error && <DataErrorState error={save.error} queryMessage="Couldn't save this watch." />}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
            <Button type="submit" disabled={!canSave || save.isPending}>{save.isPending ? "Saving" : "Save watch"}</Button>
          </div>
        </form>
      </SheetContent>
    </Sheet>
  );
}

function Field({ label, hint, children }) {
  return (
    <label className="grid gap-1.5 text-sm">
      <span className="font-medium">{label}</span>
      {children}
      {hint && <span className="text-xs text-muted-foreground">{hint}</span>}
    </label>
  );
}
