import React, { lazy, Suspense } from "react";
import { cn } from "@/lib/utils";

const MarkdownRenderer = lazy(() => import("./markdown-renderer"));

// Empty threads, review lists and the demo landing page don't need a parser.
export const MarkdownContent = React.memo(function MarkdownContent({ value, className }) {
  return (
    <div className={cn("ui-markdown", className)}>
      {value && (
        <Suspense fallback={<div className="whitespace-pre-wrap">{value}</div>}>
          <MarkdownRenderer value={value} />
        </Suspense>
      )}
    </div>
  );
});
