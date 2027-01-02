import React from "react";
import { Badge } from "@/components/ui/badge";
import { BlueprintDetails } from "@/components/BlueprintDecision";
import { CircleCheck } from "@/components/icons";

const testLabels = {
  idle: "Stay closed", review: "Ask for approval", keep: "Keep open",
  close: "Close case", execute: "Act without approval", unclear: "Unclear",
  notify: "Notify owner", notify_only: "Monitor and notify", changes: "Propose record changes",
  automatic: "Act within policy", single: "One record, approval required",
  matches: "Matches policy", different: "Policy mismatch",
};

const disclosure = "cursor-pointer py-2 font-medium text-heading";
const instructions = "max-w-prose whitespace-pre-wrap pb-3 leading-relaxed";

function RevisionSummary({ skill, decision }) {
  const before = skill.previous;
  // Boundary cases can test the same rule twice. Show one correction per rule.
  // Old reviews only contain the before and after decisions.
  const changes = new Set();
  const skipped = before.tests.some(t => t.actual === "execute" && t.actual !== t.expected);
  const early = before.tests.some(t => t.actual === "close" && t.expected === "keep");
  before.tests.forEach((old, i) => {
    const next = skill.tests[i];
    if (old.actual === old.expected || next.actual !== next.expected) return;
    changes.add(next.summary || testLabels[old.actual] + " → " + testLabels[next.actual]);
  });
  return <>
    {changes.size > 0 && <div className="grid gap-2">
      {(skipped || early) && <p className="leading-5">In tests, the current skill {skipped && "skipped a permission check"}{skipped && early && " and "}{early && "closed the case too early"}.</p>}
      {!decision && <h4 className="font-medium text-heading">{skill.tests.some(t => t.summary)
        ? "What changes" : "Where version " + before.revision + " fell short"}</h4>}
      <ul className="grid gap-2">
        {[...changes].map(change => <li key={change} className="flex items-start gap-2 leading-5">
          <CircleCheck aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-success" />
          <span>{change}</span>
        </li>)}
      </ul>
    </div>}
    {decision}
    <details className="border-t">
      <summary className={disclosure}>Compare instructions</summary>
      <h5 className="mb-1 text-xs text-muted-foreground">Proposed · Version {before.revision + 1}</h5>
      <p className={instructions}>{skill.content}</p>
      <h5 className="mb-1 text-xs text-muted-foreground">Current · Version {before.revision}</h5>
      <p className={instructions}>{before.content}</p>
    </details>
  </>;
}

export default function SkillTrial({ skill, shared = false, scheduled = false, decision }) {
  const passed = skill.tests.filter(t => t.actual === t.expected).length;
  const layout = decision ? "grid min-w-0 gap-2" : "grid min-w-0 gap-3 rounded-xl border bg-raised px-4 pb-1 pt-4";
  return <section aria-label={shared ? "Shared skill review" : "Private skill review"} className={layout + " [overflow-wrap:anywhere]"}>
    {!decision && <div className="flex flex-wrap items-baseline justify-between gap-2">
      <h3 className="text-base font-semibold text-heading">{skill.name}
        {skill.previous && <span className="ml-2 whitespace-nowrap text-xs font-normal text-muted-foreground"> v{skill.previous.revision} → v{skill.previous.revision + 1}</span>}
      </h3>
      <Badge variant={skill.passed ? "success" : "warning"}>{passed} of {skill.tests.length} tests passed</Badge>
    </div>}
    {skill.previous ? <RevisionSummary skill={skill} decision={decision} /> : decision ? <>
      {decision}
      <BlueprintDetails label="Read skill instructions">
        <p className="text-muted-foreground">{skill.description}</p>
        <p className="max-w-prose whitespace-pre-wrap leading-relaxed">{skill.content}</p>
      </BlueprintDetails>
    </> : <>
      <p className="text-muted-foreground">{skill.description}</p>
      <p className={instructions}>{skill.content}</p>
    </>}
    <details open={!skill.passed} className={decision ? "border-t -mt-2" : "border-t -mt-3"}>
      <summary className={disclosure}>Review test results{decision && <span className="ml-2 text-xs font-normal text-muted-foreground"> {passed}/{skill.tests.length} passed</span>}</summary>
      <p className="text-xs leading-5 text-muted-foreground">
        {scheduled && "A scheduled count crossed its threshold. "}
        The tests used sample counts and made no record changes.
      </p>
      {skill.tests.some(t => t.expected === "single") && <p className="mt-2">The owner must approve the record change separately.</p>}
      {skill.tests.some(t => t.expected === "automatic") && <p className="mt-2">Automatic changes require a valid policy and a matching installation rule.</p>}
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
