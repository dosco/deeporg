# DeepORG website and console

Start with [foundations.css](../website/assets/css/foundations.css). Hugo fingerprints it and
Vite imports it into the console. Build both surfaces after a change to that file.
The website uses [site.css](../website/static/css/site.css) for page layouts. The console maps
the same colors and corners to Tailwind in [index.css](../serv/web/src/index.css). Its
[controls](../serv/web/src/controls.css) live in the components layer so utilities can
override a default at the call site. Both surfaces keep their own fonts and icons.

## Where space belongs

| Owner | Default | Use |
| --- | --- | --- |
| Page | `--gutter` · 16px, then 24px from 40rem | Align the heading, controls and results on one left edge. |
| Section | `--section-space` · 40–64px | Leave one gap between adjacent website sections on the same background. |
| Panel | `--panel-padding` · 16px, then 20px from 40rem | Apply once to the group. Let the contents share its edges. |
| Rows | 8px compact or 12px regular per side | Use a single rule between rows. Leave the first and last edges to the parent. |
| Controls | `--control-compact` · 32px, `--control` · 40px, `--target` · 44px | Reserve compact sizing for secondary actions. Keep space for keyboard focus and touch. |
| Corners | 8px small, 12px control, 16px panel, 20px dialog | Use a pill for actions and badges. Keep tables and dividers square. |

The website aligns navigation, page content and footer on `--page-width`. The console
shell provides `ui-page`. Start a collection with `ui-stack` and a width limit. Use
`PageHeader` for its title and actions. A titled `Panel` supplies a surface and its own
inset. Open lists can sit directly under search. Use `ui-list` inside a panel, and
`ui-metrics` for a strip of related figures. Standalone forms use `ui-standalone`.
Chat and Workbench own their scroll areas and reserve space for the mobile bars.

## Make the next action clear

- Put the current destination and the action that applies to it together. Mark the
  active link with `aria-current`. Derive all navigation from the available views.
- Give inputs a visible boundary, grouped content a shared surface, and adjacent
  rows a divider. Use `--line` for structure and `--line-strong` for inputs.
- Use the shared Button, Input and Select components. Keep a visible focus ring
  and an accessible name. Give a sheet a title, a description and space to close it.
- If an action is unavailable, explain the reason and show the step the person
  can take. Keep existing work accessible. Show pending work and how to stop it.
- Keep labels and values legible when space is tight. Wrap long identifiers,
  shrink chart bars and confine horizontal scrolling to code or wide data tables.

## Check a change

Run `npm test` and `npm run build` in `serv/web`, and `npm run build && npm run check`
in `website`. The console build updates the assets embedded by the Go service.

Check at 320, 390, 768, 1024 and 1280px, including a 720px tall desktop. Try light
and dark mode, the keyboard and a coarse pointer. Follow a result from mobile
search, exit with Escape, open More, select a catalog filter and inspect a row.
Check the offline agent and a populated thread. Compare page width to the
viewport and check for clipped controls inside panels even when the page fits.
