import React from "react";
import { ArrowRight } from "@/components/icons";

const number = new Intl.NumberFormat();
export const amount = value => /^-?\d+$/.test(value) ? number.format(BigInt(value)) : value;

// Always use the server observation time. An expiry is a review boundary,
// not evidence of a work deadline or of a consequence of delay.
export function elapsed(from, to) {
  const minutes = Math.floor((Date.parse(to) - Date.parse(from)) / 60000);
  if (!Number.isFinite(minutes) || minutes < 0) return null;
  if (minutes < 1) return "less than a minute";
  if (minutes < 60) return `${minutes} min`;
  if (minutes < 1440) return [Math.floor(minutes / 60) + " hr", minutes % 60 ? minutes % 60 + " min" : ""].join(" ").trim();
  const days = Math.floor(minutes / 1440);
  return days === 1 ? "1 day" : `${days} days`;
}

const prompts = {
  answer: "Your answer can help the requester continue.",
  context: "The reviewer needs more information before answering.",
  continue: "An answer is ready. You can resume the original work.",
  check_commit: "The change may already have taken effect. Check before trying again.",
  recovery: "The original change didn’t finish. Check which steps took effect before continuing.",
};

const effects = {
  access: "Check who would gain or lose access.",
  document: "Review the proposed edits before the document changes.",
  external: "Check what will be sent to the connected service.",
  objective: "A monitor found a way to improve a saved objective. Check the proposed change.",
  plan: "The plan runs in steps. Earlier changes can remain if a later step fails.",
  delete: "This request would delete data. Check the affected records.",
  insert: "Check the new records before they’re added.",
  update: "Check which records and values would change.",
};

export function DecisionReason({ item }) {
  const { trigger, measure } = item;
  const unit = measure?.unit && measure.unit !== "number" ? " " + measure.unit : "";
  const explanation = prompts[item.kind] || effects[item.effect];
  if (!trigger && !measure && !explanation) return null;
  return <div className="min-w-0 text-sm leading-relaxed text-heading [overflow-wrap:anywhere]">
    {trigger ? <p><strong className="font-semibold">{trigger.name}</strong> · {amount(trigger.count)} at the latest check, {trigger.direction} the threshold of {amount(trigger.threshold)}.</p>
      : measure ? <div className="grid gap-0.5">
        <p className="font-medium">{measure.name}</p>
        <div className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 tabular-nums">
          {measure.projected && <span className="inline-flex min-w-0 flex-wrap items-center gap-x-1.5">
            Projected <span>{amount(measure.before)}</span>
            <ArrowRight aria-hidden="true" className="size-3.5" /><span className="sr-only">to</span>
            <strong className="font-semibold">{amount(measure.projected)}{unit}</strong>
          </span>}
          <span>Target {measure.comparison} {amount(measure.target)}{unit}</span>
        </div>
      </div>
      : <p>{explanation}</p>}
  </div>;
}
