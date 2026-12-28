import React, { lazy, Suspense, useState } from "react";
import { Button } from "@/components/ui/button";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { GraphQLText } from "./GraphQLBlock";

const CodeEditor = lazy(() => import("./CodeEditor"));

// Match the two rules understood by setup/roles. The form still submits the
// structured fields to grantForRule, which validates and types the literal.
// Keep numeric text intact, including IDs outside the JS safe integer range.
export function parseRoleFilter(source, columns) {
  const match = source.match(/^\s*\{\s*([A-Za-z_]\w*)\s*:\s*\{\s*eq\s*:\s*(\$user_email|"[^"\\\r\n\t]*"|true|false|-?\d+(?:\.\d+)?(?:[Ee][+-]?\d+)?)\s*\}\s*\}\s*$/);
  if (!match || !columns.includes(match[1])) return null;
  const [, column, literal] = match;
  if (literal === "$user_email") return { column, equals: "email", value: "" };
  const value = literal.startsWith('"') ? literal.slice(1, -1).trim() : literal;
  return value ? { column, equals: "value", value } : null;
}

export function RoleFilter({ table, rule, onApply, disabled }) {
  const literal = rule.equals === "email" ? "$user_email" : JSON.stringify(rule.value);
  const source = `{ ${rule.column}: { eq: ${literal} } }`;
  const [draft, setDraft] = useState(null);
  const parsed = draft != null && parseRoleFilter(draft, table.columns || []);
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-2 pl-4">
      <pre className="whitespace-pre-wrap break-all rounded-lg bg-accent px-3 py-2 text-xs"><GraphQLText value={source} /></pre>
      <Button type="button" size="sm" variant="ghost" disabled={disabled} onClick={() => setDraft(source)}>Edit filter</Button>
      <Sheet open={draft != null} onOpenChange={(open) => { if (!open) setDraft(null); }}>
        <SheetContent className="w-[min(30rem,92vw)] overflow-y-auto">
          <SheetHeader className="pr-8">
            <SheetTitle>Row filter for {table.name}</SheetTitle>
            <SheetDescription>Match one column with <code>eq</code>. Enter a value or use <code>$user_email</code> for the signed-in person's email. The server uses the column type when saving the value.</SheetDescription>
          </SheetHeader>
          <div className="my-4 h-44 rounded-xl bg-background">
            <Suspense fallback={<p className="p-3">Opening editor…</p>}>
              {draft != null && <CodeEditor label="Row filter" compact columns={table.columns || []} value={draft} onChange={setDraft} />}
            </Suspense>
          </div>
          <p role="status" className="mb-4 text-sm text-muted-foreground">
            {parsed ? "Use this filter to update the form, then save the role." : "Choose a column from this table and match it to one value. Press Ctrl+Space for suggestions."}
          </p>
          <Button type="button" disabled={!parsed || disabled} onClick={() => { onApply(parsed); setDraft(null); }}>Use filter</Button>
        </SheetContent>
      </Sheet>
    </div>
  );
}
