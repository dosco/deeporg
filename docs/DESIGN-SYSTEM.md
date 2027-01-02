# DeepORG website and console

Start with [foundations.css](../website/assets/css/foundations.css). Hugo fingerprints it and
Vite imports it into the console. Build both surfaces after a change to that file.
The website uses [site.css](../website/static/css/site.css) for page layouts. The console uses
neutral surfaces and text alongside shared brand and status colors in [index.css](../serv/web/src/index.css). Its
[controls](../serv/web/src/controls.css) live in the components layer so utilities can
override a default at the call site. Both surfaces keep their own fonts and icons.

## Where space belongs

| Owner | Default | Use |
| --- | --- | --- |
| Page | `--gutter` · 16px, then 24px from 40rem | Align the heading, controls and results on one left edge. |
| Section | `--section-space` · 40–64px | Leave one gap between adjacent website sections on the same background. |
| Panel | `--panel-padding` · 16px, then 20px from 40rem | Apply once to the group. Let the contents share its edges. |
| Rows | 8px compact or 12px regular per side | Use a single rule between rows. Leave the first and last edges to the parent. |
| Controls | 32px compact, 36px standard button, 40px standard field, 44px touch target | Use compact sizing for secondary actions. Keep space for keyboard focus and touch. |
| Corners | 8px small, 12px control, 16px panel, 20px dialog | Use small corners on standard and compact buttons. Use a pill for badges. Keep tables and dividers square. |

The website aligns navigation, page content and footer on `--page-width`. The console
shell provides `ui-page`. Start a collection with `ui-stack` and a width limit. Use
`PageHeader` for its title and actions. A titled `Panel` supplies a surface and its own
inset. Open lists can sit directly under search. Use `ui-list` inside a panel, and
`ui-metrics` for a strip of related figures. Standalone forms use `ui-standalone`.
Chat and Workbench own their scroll areas and reserve space for the mobile bars.

## Console navigation

The [console header](../serv/web/src/components/Layout/Header.jsx) becomes a full-height
sidebar on desktop. Leave most of its height for destinations and the current page's
list. The account switcher and collapse button share the logo row. Search sits
directly below. The theme button shares the profile row, and the profile panel
offers direct access to all three themes.

- Keep destination names visible in the expanded sidebar. Use icons for familiar
  utility actions. Give each one an accessible name and a tooltip that also works
  on keyboard focus. Make the current account and theme available without relying on hover.
- Group related links under short headings. Hide the workspace switch when only
  one workspace is available. Use [the workspace registry](../serv/web/src/app/workspaces.js)
  for labels, icons and visibility so search and navigation agree. Use neutral
  icons in the rail, More menu and search.
- Use a subtle neutral fill and stronger text for the current destination. Keep
  hover lighter and keyboard focus distinct. Keep the middle list scrollable so
  the profile remains reachable on short screens.
- On phones, keep the main destinations stable and put the rest in More. Verify
  that a saved desktop collapse preference leaves the mobile controls usable.

## Reuse console controls

Start with [page components](../serv/web/src/components/ui.jsx) and the
[control library](../serv/web/src/components/ui/). If the same adjustment is
needed on two pages, make it in the component and check both pages.

| Need | Use |
| --- | --- |
| A titled section or a single item | Use `Panel` for a heading and optional actions. Use `Card` with `as="article"`, `as="li"` or `as="form"` to keep the item's semantics. |
| Form fields | Use `Input` for text, checkboxes and radios, `Textarea` for multiline text and `Select` for a choice. Use `compact` in dense forms and `compose` for text inside a shared compose box. |
| List filters | Use `SearchField` and `FilterChips`. Keep icon positioning and text padding inside the control. |
| Actions | Use `Button` with `size="toolbar"` for grouped tools, or `size="inline" variant="quiet"` for a secondary text action. Use `RowButton` when the whole row opens an item. |
| Copying | Use `CopyButton` beside existing content, or `CopyLine` for a selectable command or link. Both report the clipboard result. |
| Data and status | Use `Table` for read-only rows, `Badge` or `StatusPill` for status, and `Alert` for messages that need attention. |
| Dialogs | Use `Sheet` for side panels and `Modal` for custom dialogs. Pass an `anchor` to position a small editor beside its trigger. |

Use `ui-action-row` to group actions so they wrap with consistent spacing. When a
card has a leading icon, align its actions with the copy. Standard and compact
buttons and inline actions in these rows have a 44px minimum height on narrow
screens and with coarse pointers.

Keep native elements for hidden upload and autofill fields, editors whose text
must line up with a cursor overlay, and interactive grids or timelines with
their own keyboard navigation. Preserve their labels and focus behavior.

### Dropdowns

Use [Select](../serv/web/src/components/ui/select.jsx) for single-choice dropdowns.
It keeps the native keyboard and touch picker. The shared component hides the
browser arrow, reserves 36px at the end of the field and places a 16px chevron
12px from the edge. The icon lets clicks pass through to the field.

```jsx
import { Select } from "@/components/ui/select";

<Select aria-label="Sort documents" value={sort} onChange={event => setSort(event.target.value)}>
  <option value="Recent">Recent</option>
  <option value="Title">Title A–Z</option>
</Select>
```

Use `compact` in dense toolbars. Put layout classes such as `w-full` or `max-w-sm`
on the wrapper through `className`. Leave arrow positioning and end padding to
the component. Check the longest option at a narrow width, including focus and
disabled states. Keep the chevron visible when the text truncates.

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

## Charts and figures

Use a short finding and a period or comparison baseline when both are known.
Group related headline figures with `ui-metrics` and `Metric`. Show the unit,
direction of change and any denominator needed to interpret the value. Reserve
amber emphasis for a documented exception or a decision that needs attention.

Use the shared [chart renderer](../serv/web/src/pages/AnswerDisplay.jsx) and its
[styles](../serv/web/src/pages/answer-display.css) for supported data in Universal
Docs, saved reports and agent answers. Give the plot a quiet panel, fine grid, legible
dates and directly visible values. Pulse uses a blue-tinted chart panel and colors
each trend and its label to match. Its 3D view adds shaded planes and a finer grid.
For overlapping trends, pair distinct line patterns with the console's
series colors. Use a restrained area fill for trends and
zero-based horizontal bars for rankings. Match the chart to the
reader's light or dark theme. Apply the same palette, labels and emphasis in
static figures, with a legible light version for print.

Keep the source and time range available with the plot. Use one scale for
comparable units, and use a shared scale for side-by-side snapshots of the same
measure. Represent gaps as missing evidence or show the rows in a table. Provide
exact values in a table and support keyboard and touch inspection. Default trend
charts to the projected 3D view. Plot time horizontally and value vertically,
with depth separating series. Offer 2D for reading intersecting series against a
common axis. Preserve the same domain, periods, values and selected observation
when switching. Use flat bars for rankings.

## Check a change

Run `npm test` and `npm run build` in `serv/web`, and `npm run build && npm run check`
in `website`. The console build updates the assets embedded by the Go service.
When changing a first-party console GraphQL operation, run `go generate ./serv/webui.go`
from the repository root before building. The Go definitions produce the browser's GraphQL documents.

Check at 320, 390, 768, 1024 and 1280px, including a 720px tall desktop. Try light
and dark mode, the keyboard and a coarse pointer. Follow a result from mobile
search, exit with Escape, open More, select a catalog filter and inspect a row.
Check the offline agent and a populated thread. Compare page width to the
viewport and check for clipped controls inside panels even when the page fits.
