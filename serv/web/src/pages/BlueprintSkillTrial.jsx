import React from "react";
import { Badge } from "@/components/ui/badge";

const testLabels = {
  idle: "Stay closed", review: "Ask for approval", keep: "Keep open",
  close: "Close case", execute: "Act without approval", unclear: "Unclear",
  matches: "Matches policy", different: "Policy mismatch",
};

function RevisionSummary({ skill }) {
  const before = skill.previous;
  return <>
    <div className="grid gap-2 rounded-lg bg-muted p-3">
      <h4 className="font-medium text-heading">Where version {before.revision} fell short</h4>
      <ul className="grid gap-2">
        {before.tests.map((test, i) => test.actual !== test.expected && <li key={i} className="grid gap-0.5">
          <span>{test.situation}</span>
          <span className="text-xs text-muted-foreground">{testLabels[test.actual]} → {testLabels[skill.tests[i].actual]}</span>
        </li>)}
      </ul>
      <details>
        <summary className="cursor-pointer font-medium">Read the current instructions</summary>
        <p className="mt-2 max-w-prose whitespace-pre-wrap leading-relaxed">{before.content}</p>
      </details>
    </div>
    <h4 className="font-medium text-heading">Proposed instructions for version {before.revision + 1}</h4>
  </>;
}

export default function SkillTrial({ skill, shared = false }) {
  const passed = skill.tests.filter(t => t.actual === t.expected).length;
  return <section aria-label={shared ? "Shared skill review" : "Private skill review"} className="grid min-w-0 gap-3 rounded-xl border bg-raised p-4 [overflow-wrap:anywhere]">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <h3 className="text-base font-semibold text-heading">{skill.name}</h3>
      <Badge variant={skill.passed ? "success" : "warning"}>{passed} of {skill.tests.length} tests passed</Badge>
    </div>
    <p className="text-muted-foreground">{skill.description}</p>
    {skill.previous && <RevisionSummary skill={skill} />}
    <p className="max-w-prose whitespace-pre-wrap leading-relaxed">{skill.content}</p>
    <details open={!skill.passed} className="border-t pt-3">
      <summary className="cursor-pointer font-medium">Review test results</summary>
      <p className="mt-2 text-xs text-muted-foreground">The agent used these instructions on sample counts and described the changes it would propose. DeepORG checked its answers against the monitor and policy. No records were changed.</p>
      <ul className="mt-2 divide-y">
        {skill.tests.map((test, i) => <li key={i} className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 py-2">
          <span className="min-w-0 flex-[1_1_16rem]">{test.situation}</span>
          <div className="grid gap-1">
            {skill.previous && <span className="text-xs text-muted-foreground">Before · {testLabels[skill.previous.tests[i].actual]}</span>}
            <span className="font-medium">{skill.previous && "After · "}{testLabels[test.actual]}</span>
            {test.actual !== test.expected && test.actual !== "different" && <span className="text-xs text-destructive">Expected {testLabels[test.expected].toLowerCase()}</span>}
          </div>
        </li>)}
      </ul>
    </details>
  </section>;
}
