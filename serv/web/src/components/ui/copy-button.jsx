import * as React from "react";
import { Check, Copy } from "@/components/icons";

import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

export function CopyButton({ text, label = "Copy", copiedLabel = "Copied", className }) {
  const [copied, setCopied] = React.useState(false);

  async function handleCopy(event) {
    await copyText(text || "", event.currentTarget);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1400);
  }

  return (
    <Tooltip label={copied ? copiedLabel : label}>
      <Button type="button" variant="ghost" size="icon" className={cn("size-7 rounded-md", className)} onClick={handleCopy}>
        {copied ? <Check className="size-3.5" aria-hidden="true" /> : <Copy className="size-3.5" aria-hidden="true" />}
        <span className="sr-only">{copied ? copiedLabel : label}</span>
      </Button>
    </Tooltip>
  );
}

async function copyText(text, trigger) {
  if (navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return;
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
    document.execCommand("copy");
  } finally {
    textarea.remove();
    trigger.focus({ preventScroll: true });
  }
}
