import { expect, it } from "vitest";
import { cursorContext, operationKind, tokens } from "./syntax";
import { parseRoleFilter } from "./RoleFilter";

it.each([
  ["{ ord", "field", [], "ord"],
  ["query List($id: ID!) { recent: orders(id: $id) { cu", "field", ["orders"], "cu"],
  ['{ orders(where: { note: { eq: "} # (" } }) @skip(if: false) { customer { em', "field", ["orders", "customer"], "em"],
  ['{ orders(where: { and: [ { status: { eq: "paid" } }, { id: { gt', "where", ["orders", "id"], "gt"],
  ["{ orders(where: { customer: { em", "where", ["orders", "customer"], "em"],
  ["{ orders(where: { id: { gt: 12 } }, ord", "argument", ["orders"], "ord"],
  ["{ orders(order_by: [{ pr", "order_by", ["orders"], "pr"],
  ["{ orders { id # }\n account { em", "field", ["orders", "account"], "em"],
  ["{ orders { ...Amounts account { em", "field", ["orders", "account"], "em"],
  ["{ orders { ... on orders { account { em", "field", ["orders", "account"], "em"],
  ['{ orders(where: { note: { eq: """a\n{ b""" } }) { to', "field", ["orders"], "to"],
  ["{ orders @th", "directive", [], "th"],
])("finds cursor context for %s", (source, scope, path, prefix) => {
  expect(cursorContext(source)).toEqual({ scope, path, prefix, operation: "query" });
});

it("tracks mutations and subscriptions without parsing a complete document", () => {
  expect(cursorContext("mutation Close { tickets(update: { sta")).toEqual({
    operation: "mutation", path: ["tickets"], scope: "update", prefix: "sta",
  });
  expect(operationKind("\uFEFF # mutation\n subscription Events { rows { value } }")).toBe("subscription");
  expect(operationKind('{ x(where: { value: { eq: "subscription" } }) { id } }')).toBe("query");
  expect(operationKind("fragment Values on orders { id } subscription Events { orders { ...Values } }")).toBe("subscription");
  expect(() => operationKind("mutation { orders(delete: true) { id } } query { orders { id } }")).toThrow(/one operation/);
  expect(() => operationKind("mutation { orders(delete: true) { id } } query Next {")).toThrow(/one operation/);
  expect(operationKind("subscription Events { orders { ...Values } } fragment Values on orders { id }")).toBe("subscription");
});

it.each([
  '{ orders(where: { note: { eq: "secret',
  '{ orders(where: { note: { eq: """secret\nmore',
  "{ orders { # private",
  "{ orders(id: $secret",
  "query List($token: Str",
  "{ orders(where: { status: { in: [SECRET",
  "{ orders @include(if: tru",
  "mutation { orders(update: { status: CLOSED",
  "{ orders(where: { email: { eq: @private",
  "{ orders { " + "x".repeat(257),
  "{ orders(limit: 1e",
])("does not request completion for literals or comments in %s", (source) => {
  expect(cursorContext(source)).toBeNull();
});

it("retains original query text when highlighting", () => {
  const query = '# unchanged\nmutation { users(update: { name: "<tag> & 🚀" }) { id } }';
  expect([...tokens(query)].map(({ text }) => text).join("")).toBe(query);
});

it("round-trips the existing filter grammar and rejects changes it cannot represent", () => {
  const parse = (source) => parseRoleFilter(source, ["id", "owner"]);
  expect(parse("{id: { eq: 9007199254740993 }}")).toEqual({ column: "id", equals: "value", value: "9007199254740993" });
  expect(parse("{ owner: { eq: $user_email } }")).toEqual({ column: "owner", equals: "email", value: "" });
  expect(parse('{ owner: { eq: "$user_email" } }')).toEqual({ column: "owner", equals: "value", value: "$user_email" });
  for (const invalid of ["{ unknown: { eq: true } }", "{ id: { gt: 1 } }", "{ id: { eq: 1 }, owner: { eq: $user_email } }", "{ id: { eq: $id } }"]) {
    expect(parse(invalid)).toBeNull();
  }
});
