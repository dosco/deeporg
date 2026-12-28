import { expect, it } from "vitest";
import { completionContext, indentQuery, keyEdit } from "./editing";

it("pairs delimiters even when replacing a selection and indents between them", () => {
  expect(keyEdit("old", 0, "{", 3)).toEqual({ text: "{}", offset: 1 });
  expect(keyEdit("{}", 1, "Enter")).toEqual({ text: "\n  \n", offset: 3 });
  expect(keyEdit("{}", 1, "}")).toEqual({ skip: true });
  expect(keyEdit("{}", 1, "Backspace")).toEqual({ from: 0, to: 2, text: "", offset: 0 });
  expect(keyEdit("# text", 6, "{")).toBeNull();
  expect(keyEdit('"text', 5, "(")).toBeNull();
  expect(keyEdit("old", 0, "Backspace", 3)).toBeNull();
});

it("preserves comments and multiline string data during indentation", () => {
  const literal = '"""first\n  {\n # last }"""';
  const query = '{\norders(note: ' + literal + ') { # (\nid\n}\n}';
  expect(indentQuery(query)).toBe('{\n  orders(note: ' + literal + ') { # (\n    id\n  }\n}');
});

it("restricts role completions to columns, equality and the current email variable", () => {
  const columns = ["owner", "plan"];
  expect(completionContext("{ ow", columns)).toEqual({ local: columns, prefix: "ow" });
  expect(completionContext("{ owner: { e", columns)).toEqual({ local: ["eq"], prefix: "e" });
  expect(completionContext("{ owner: { eq: $us", columns)).toEqual({ local: ["$user_email"], prefix: "$us" });
  expect(completionContext('{ owner: { eq: "secret', columns)).toBeNull();
});
