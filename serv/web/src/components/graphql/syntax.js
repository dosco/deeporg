// The same lexer colors snippets and editable documents. It accepts incomplete
// input and never interprets punctuation inside strings or comments as syntax.
const tokenPattern = /\s+|#[^\r\n]*|"""|"(?:\\[^\r\n]|[^"\\\r\n])*"?|\.\.\.|[$@]?[A-Za-z_]\w*|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?|./y;
const blockEnd = /(?:\\"""|(?!""")[\s\S])*?(?:"""|$)/y;
const keywords = new Set(["query", "subscription", "mutation", "fragment", "on"]);
const name = /^[A-Za-z_]\w*$/;

function readToken(source, pos, state) {
  tokenPattern.lastIndex = pos;
  let text = state.block ? "" : tokenPattern.exec(source)[0];
  let kind = null;
  if (state.block || text === '"""') {
    blockEnd.lastIndex = pos + text.length;
    const rest = blockEnd.exec(source)[0];
    state.block = !rest.endsWith('"""') || rest.endsWith('\\"""');
    text += rest;
    kind = "string";
  } else if (text.startsWith('"')) kind = /^\s*:/.test(source.slice(pos + text.length)) ? "propertyName" : "string";
  else if (text.startsWith("#")) kind = "comment";
  else if (text.startsWith("$")) kind = "variableName";
  else if (text.startsWith("@")) kind = "meta";
  else if (/^-?\d/.test(text)) kind = "number";
  else if (keywords.has(text)) kind = "keyword";
  else if (["true", "false", "null"].includes(text)) kind = "atom";
  else if (name.test(text)) kind = /^\s*:/.test(source.slice(pos + text.length)) ? "propertyName" : "name";
  return { text, kind };
}

export function* tokens(source, state = {}) {
  for (let pos = 0; pos < source.length;) {
    const token = readToken(source, pos, state);
    pos += token.text.length;
    yield token;
  }
}

export function operationKind(source) {
  // GraphJin executes the first operation, even when a client supplies an
  // operationName. Allow fragments in either position but don't silently run
  // a different operation from the one the user was editing.
  let depth = 0;
  let definition;
  let operation;
  for (const { text, kind } of tokens(source)) {
    if (kind === "comment" || !text.trim() || text === ",") continue;
    if (!definition && operation && text !== "fragment") {
      throw new Error("Run one operation at a time. You can include its fragments.");
    }
    definition ??= text;
    if (text === "{" || text === "(") depth++;
    if (text === "}" || text === ")") depth--;
    if (text === "}" && depth === 0) {
      if (definition !== "fragment") operation = definition;
      definition = undefined;
    }
  }
  const current = operation ?? definition;
  return current === "subscription" || current === "mutation" ? current : "query";
}

// Only send the selection path and identifier being completed. In particular
// skip variable definitions, filter values, directive arguments and comments.
export function cursorContext(source) {
  // Scan backwards only through the current token. Searching the whole
  // document with an end-anchored regex can rescan long literals repeatedly.
  let from = source.length;
  while (from && /\w/.test(source[from - 1])) {
    if (source.length - from === 256) return null;
    from--;
  }
  const prefix = source.slice(from);
  if (/^(?:__|\d)/.test(prefix)) return null;
  const before = source.slice(0, from);
  let operation = "query";
  const stack = [];
  let frame = { scope: "document", path: [] };
  for (const { text, kind } of tokens(before)) {
    if (!text.trim() || text === ",") continue;
    if (kind === "comment") {
      if (before.endsWith(text)) return null;
      continue;
    }
    if (kind === "string" && before.endsWith(text)) return null;
    if (text === "(" || text === "{" || text === "[") {
      if (stack.length > 64) return null;
      let { path, scope, field, key, directive } = frame;
      if (scope === "document") {
        scope = text === "{" ? "field" : "skip";
        if (frame.fragment && field) path = [field];
      } else if (scope === "field") {
        if (text === "(" && directive) scope = "skip";
        else {
          if (field && !frame.inline) path = [...path, field];
          scope = text === "(" ? "argument" : "field";
        }
      } else if (scope === "argument") {
        scope = ({ orderBy: "order_by", order: "order_by" })[key] || key;
      } else if (scope === "where" && key && !["and", "or", "not", "_and", "_or", "_not"].includes(key)) {
        path = [...path, key];
      }
      frame.value = false;
      frame.directive = false;
      stack.push(frame);
      frame = { scope, path, open: text };
    } else if ([")", "}", "]"].includes(text)) {
      if (!stack.length) return null;
      frame = stack.pop();
      if (text !== ")") {
        frame.field = null;
        frame.inline = false;
      }
    } else if (kind === "meta" || text === "@") {
      frame.directive = true;
    } else if (frame.scope === "document") {
      if (["query", "subscription", "mutation"].includes(text)) {
        operation = text;
        frame.fragment = false;
      }
      if (text === "fragment") frame.fragment = true;
      frame.field = text;
    } else if (frame.scope === "field") {
      if (text === "...") frame.inline = "spread";
      if (name.test(text)) {
        if (frame.inline === "spread") {
          // A named spread ends here. Only "... on Type" opens an
          // inline selection that keeps the current table path.
          frame.inline = text === "on";
        }
        frame.field = text;
        frame.directive = false;
      }
    } else if (text === ":") {
      frame.value = true;
    } else if (frame.value) {
      frame.value = false;
      frame.key = null;
    } else if (name.test(text)) {
      frame.key = text;
    }
  }
  if (frame.open === "[") return null;
  if (before.endsWith("@")) {
    return frame.scope === "field" || frame.scope === "document" ? { scope: "directive", operation, path: [], prefix } : null;
  }
  if (before.endsWith("$")) return null;
  const { scope, path } = frame;
  if (frame.value) {
    if (scope === "order_by") return { local: ["asc", "desc"], prefix };
    return null;
  }
  if (scope === "document") return { local: ["query", "mutation", "subscription", "fragment"], prefix };
  if (!["field", "argument", "order_by", "where", "insert", "update", "upsert"].includes(scope) || path.length > 16) return null;
  return { operation, path, scope, prefix };
}
