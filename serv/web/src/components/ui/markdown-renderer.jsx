import React, { useId } from "react";
import { GraphQLBlock } from "@/components/graphql/GraphQLBlock";
import { Input } from "./input";
import { CopyButton } from "./copy-button";
import { parseMarkdown } from "./markdown-blocks";
import { inline } from "./markdown-inline";

const styles = {
  p: "m-0 leading-6",
  h1: "m-0 text-lg font-semibold leading-7 tracking-normal",
  h2: "m-0 text-base font-semibold leading-6 tracking-normal",
  h3: "m-0 text-sm font-semibold leading-6 tracking-normal",
  ul: "m-0 grid list-disc gap-1.5 pl-5",
  ol: "m-0 grid list-decimal gap-1.5 pl-5",
};

function CodeBlock({ block: { language, text } }) {
  if (/^(graphql|gql)$/i.test(language)) return <GraphQLBlock value={text} editable />;
  return (
    <div className="group/code relative overflow-hidden rounded-2xl bg-card">
      <CopyButton text={text} label="Copy code" copiedLabel="Copied code"
        className="absolute right-2 top-2 opacity-0 transition group-hover/code:opacity-100 focus-visible:opacity-100" />
      <pre className="m-0 max-h-96 overflow-auto p-3 pr-12 text-xs leading-5">
        <code className="font-mono text-foreground/90">{text}</code>
      </pre>
    </div>
  );
}

function renderBlock(block, key, doc) {
  const Tag = block.kind;
  switch (Tag) {
    case "literal": return <p key={key} className="whitespace-pre-wrap">{block.text}</p>;
    case "hr": return <hr key={key} />;
    case "code": return <CodeBlock key={key} block={block} />;
    case "quote":
      return (
        <blockquote key={key} className="m-0 border-l-2 border-primary/45 bg-muted/38 py-2 pl-3 text-muted-foreground">
          <div className="grid gap-2">{block.children.map((child, i) => renderBlock(child, i, doc))}</div>
        </blockquote>
      );
    case "ol":
    case "ul":
      return (
        <Tag key={key} start={block.start} className={styles[Tag]}>
          {"\n"}
          {block.items.map(({ checked, children }, i) => (
            <li key={i} className="pl-1 leading-6">
              {checked != null && <><Input type="checkbox" checked={checked} disabled />{" "}</>}
              {children.map((child, j) => j === 0 && child.kind === "p" ? inline(child.text, doc) : renderBlock(child, j, doc))}
              {"\n"}
            </li>
          ))}
        </Tag>
      );
    case "table":
      return (
        <div key={key} className="overflow-x-auto [&_td:first-child]:pl-0 [&_th:first-child]:pl-0">
          <table className="w-full border-collapse text-left text-xs">
            <thead className="text-foreground"><tr>{block.headers.map((cell, i) => (
              <th key={i} style={{ textAlign: block.align[i] }}
                className="px-3 py-2 font-mono text-[0.6875rem] font-medium uppercase tracking-[0.06em] text-muted-foreground">
                {inline(cell, doc)}
              </th>
            ))}</tr></thead>
            <tbody>{block.rows.map((row, j) => (
              <tr key={j}>{row.map((cell, i) => (
                <td key={i} style={{ textAlign: block.align[i] }} className="px-3 py-1.5 align-top tabular-nums">{inline(cell, doc)}</td>
              ))}</tr>
            ))}</tbody>
          </table>
        </div>
      );
    default:
      return <Tag key={key} className={styles[Tag]}>{inline(block.text, doc)}</Tag>;
  }
}

export default function MarkdownRenderer({ value }) {
  const doc = { ...parseMarkdown(value), id: useId() + "-note-", used: new Map() };
  const content = doc.blocks.map((block, i) => renderBlock(block, i, doc));
  return (
    <>
      {content}
      {doc.used.size > 0 && (
        <ol aria-label="Footnotes" className="list-decimal border-t pl-5 pt-2 text-sm">
          {Array.from(doc.used, ([name, number]) => (
            <li id={doc.id + number} key={name}>{inline(doc.notes.get(name), doc)}</li>
          ))}
        </ol>
      )}
    </>
  );
}
