import * as React from "react";
import { Check, CircleAlert, Copy } from "@/components/icons";

import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

export function CopyLine({ label, text }) {
  return (
    <div className="flex min-w-0 items-start gap-3">
      <code aria-label={label} className="min-w-0 flex-1 select-all break-all font-mono text-[0.8125rem] leading-6">{text}</code>
      <CopyButton label={`Copy ${label}`} text={text} />
    </div>
  );
}

export function CopyButton({ text, label = "Copy", copiedLabel = "Copied", className }) {
  const [result, setResult] = React.useState(null);
  const current = result?.text === text ? result : null;
  const hint = current ? (current.success ? copiedLabel : "Copy failed") : label;
  const Icon = current ? (current.success ? Check : CircleAlert) : Copy;

  React.useEffect(() => {
    if (!result) return;
    const timer = window.setTimeout(() => setResult(null), 1600);
    return () => window.clearTimeout(timer);
  }, [result]);

  async function handleCopy(event) {
    const success = await copyText(text || "", event.currentTarget);
    setResult({ text, success });
  }

  return (
    <Tooltip label={hint}>
      <Button type="button" variant="ghost" size="icon-xs" className={cn("rounded-md", className)} onClick={handleCopy}>
        <Icon className={cn("size-3.5", current && !current.success && "text-destructive")} aria-hidden="true" />
        <span className="sr-only" aria-live="polite">{hint}</span>
      </Button>
    </Tooltip>
  );
}

async function copyText(text, trigger) {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall back for browsers that expose clipboard but deny the async call.
    }
  }
  const textarea = document.createElement("textarea");
  textarea.value = text;
  textarea.setAttribute("readonly", "");
  textarea.style.position = "fixed";
  textarea.style.opacity = "0";
  // The rest of the document is inert while a modal is open.
  (trigger.closest("dialog") ?? document.body).appendChild(textarea);
  try {
    textarea.select();
    return document.execCommand("copy");
  } catch {
    return false;
  } finally {
    textarea.remove();
    trigger.focus({ preventScroll: true });
  }
}
