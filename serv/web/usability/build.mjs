// Build the exercise separately so test records and simulated responses
// never ship inside the service. Open the output directly in a browser.
import { build } from "vite";
import { writeFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";

const release = process.argv[3] === "--release";
const live = process.argv[3] === "--live" || release;
const example = process.argv[3] === "--example";
const root = fileURLToPath(new URL("../", import.meta.url));
const result = await build({
  root, base: "./",
  build: {
    write: false, cssCodeSplit: false, modulePreload: false,
    rolldownOptions: { input: root + (release ? "usability/release.jsx" : live ? "usability/live.jsx" : example ? "usability/assisted.jsx" : "usability/permissions.jsx"), output: { codeSplitting: false } },
  },
});
const script = result.output.find((f) => f.isEntry).code.replaceAll(/<\/script/gi, "<\\/script");
const css = result.output.find((f) => f.fileName.endsWith(".css")).source;
await writeFile(process.argv[2] || "permissions-trial.html", `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; ${live ? "connect-src 'self';" : ""} style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:; form-action 'none'">
<title>DeepORG · ${example ? "Ask about access" : "One minute for access"}</title><style>${css}</style></head>
<body><div id="root"></div><script type="module">${script}</script></body></html>`);
