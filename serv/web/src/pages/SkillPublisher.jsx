import React from "react";
import { Input } from "@/components/ui/input";

import { Button } from "@/components/ui/button";
import { Panel } from "../components/ui";

export default function SkillPublisher({ skill, targets, account, onPublish, onCancel, pending, error, stale, kind = "skill", children }) {
  const editor = React.useRef(null);
  const [audiences, setAudiences] = React.useState(() => {
    const selected = skill.audiences ?? [{ account_id: account }];
    return selected.flatMap((audience) => {
      const target = targets.find((entry) => entry.id === audience.account_id);
      return target ? [{ ...audience, access_revision: target.access_revision }] : [];
    });
  });
  React.useEffect(() => editor.current?.focus(), []);

  function select(target, labelID, checked) {
    const matches = (audience) => audience.account_id === target.id;
    setAudiences((current) => {
      const remaining = current.filter((audience) => !matches(audience) ||
        (labelID && audience.label_id && audience.label_id !== labelID));
      return checked
        ? [...remaining, { account_id: target.id, label_id: labelID, access_revision: target.access_revision }]
        : remaining;
    });
  }

  return (
    <Panel title={skill.name ? `Publish ${skill.name}` : `Edit restricted ${kind} audience`}>
      <div ref={editor} tabIndex={-1} className="grid gap-4">
        {skill.description && <p className="text-sm text-muted-foreground">{skill.description}</p>}
        {skill.content && <pre className="max-h-64 overflow-auto whitespace-pre-wrap break-words rounded-lg border border-border p-3 text-sm">{skill.content}</pre>}
        {children}
        <fieldset disabled={pending || stale} className="grid gap-3">
          <legend className="mb-2 font-medium">Who can use this {kind}?</legend>
          {targets.map((target) => {
            const selected = audiences.filter((audience) => audience.account_id === target.id);
            const everyone = selected.some((audience) => !audience.label_id);
            return (
              <fieldset key={target.id} className="grid gap-2 rounded-lg border border-border px-3 pb-3">
                <legend className="px-1 text-sm font-medium">{target.name}</legend>
                <label className="flex items-center gap-2 text-sm">
                  <Input type="checkbox" checked={everyone} onChange={(event) => select(target, "", event.target.checked)} />
                  Everyone in {target.name}
                </label>
                {target.labels.map((label) => (
                  <label key={label.id} className="flex items-center gap-2 pl-4 text-sm">
                    <Input
                      type="checkbox"
                      checked={selected.some((audience) => audience.label_id === label.id)}
                      onChange={(event) => select(target, label.id, event.target.checked)}
                    />
                    {label.name}
                  </label>
                ))}
              </fieldset>
            );
          })}
        </fieldset>
        {(error || stale) && <p role="alert" className="text-sm text-destructive">{error?.message || `This ${kind} has changed. Open it again to review the latest version.`}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onCancel} disabled={pending}>Cancel</Button>
          <Button type="button" disabled={!audiences.length || pending || stale} onClick={() => onPublish(audiences)}>
            {skill.status === "recommended" ? "Approve and publish" : `Publish ${kind}`}
          </Button>
        </div>
      </div>
    </Panel>
  );
}
