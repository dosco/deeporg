# DeepORG Website

This directory contains the Hugo-based DeepORG website (DeepORG was formerly
GraphJin). Content is written as Markdown under `content/`, layouts live under
`layouts/`, and static source assets live under `static/`.

## Commands

```bash
npm run dev
npm run build
npm run check
```

`npm run build` syncs the root `install.sh` into `static/install.sh`, renders
the ASCII still frames, builds the Hugo site into `public/`, and creates the
Pagefind search index. `npm run check` asserts routes, anchors, pinned copy and
links against the built site, so run it after every build.

## The homepage and the /why/ pages

The homepage is written for someone who has never heard of the product. It
gives a full section to the three reasons that define DeepORG (the agent, the
benchmark, the training environment), to standing questions, to human review and to how it
works; four more reasons share one row of cards. Each links to a deeper page.
The list lives in `data/values.yaml`; the `/why/` index and the pager on every
`/why/` page are generated from it, and `npm run check` fails if a value has no
homepage link.

The homepage uses one product name. "GraphJin" appears in the hero's "formerly"
line and in the footer, and nowhere else (`npm run check` enforces it); the
engine's own name is explained on `/why/open-engine/`.

The top nav has four destinations (Why DeepORG, Benchmark, Environment, Docs);
the docs sections are in the sidebar of every docs page.

The provider marks beside the benchmark board are listed in
`data/providers.yaml`, with where each came from. The page inlines them, so each
file in `static/logos/provider-*.svg` is a single-colour `<svg>` of `<path>`
elements and nothing else; `npm run check` refuses anything more.

The systems DeepORG connects to are listed in `data/databases.yaml` and drawn by
`{{</* database-logos */>}}` as a grid of logos. The homepage gives them a
section of their own (`#databases`, class `dx-systems`), which sizes the grid a
little tighter than the deeper pages do. A logo drawn in a dark colour sets
`on_dark: lighten` so it stays visible on the dark theme.

The link preview card is `static/og/deeporg-site-og.png`, rendered from
`scripts/og-card.html` (the command is in that file). The tab icons
`static/favicon.ico` and `static/apple-touch-icon.png` are rendered from
`static/favicon.svg`.

A `/why/` page is Markdown between `{{</* band label="…" title="…" */>}}` and
`{{</* endband */>}}`. Inside a band, `{{</* grid */>}}…{{</* endgrid */>}}`
turns a list into an open grid of facts and `{{</* note */>}}…{{</* endnote */>}}`
marks a limit worth stating.

## Interactive system map

Below the homepage hero, the `system-map` shortcode renders `data/systems.yaml` as an HTML
guide. Each system has a short explanation, a guide link and four examples.
Each example points to a different related system through `to`. When
changing a connection, put its previous destination in `alias` so saved
links still open the same example. The HTML works without JavaScript.
The homepage bundle in `assets/js/system-map.js` uses the same content for
the controls and detail card.

The overview at `/#system-map` puts all 40 systems on one surface. Each
entry in `assets/js/map-cells.js` sets a system's position and optional
weight. The order determines the system numbers. Keep that order when
adjusting the layout. The former links `/#systems-agents`,
`/#systems-operations` and `/#systems-data` now zoom to the RL environment,
Metrics and Catalog. A link such as `/#map-rl` opens the system directly
and `/#map-rl-learning` opens its reward checks.

`assets/js/map-glass.js` draws a rotating glass surface with WebGL 2 and a
Canvas 2D fallback. `assets/js/map-scene.js` uses the same moving outline for
the regions and their hit areas. As you zoom in, numbered regions reveal
their names. The labels stay upright and narrow screens use a taller layout.
Click the hero figure or map to open the full overview at `/#full-map`.
Selecting a tile zooms the same surface and overlays a card on the left
or along the bottom on a phone. Use the arrows to read its four examples.
The original shipping example is still available at `/#map-hub`.

Hovering or focusing a system draws its four connections on the same glass
surface. The guided tours at `/#journey-shipping`, `/#journey-rl` and
`/#journey-permissions` follow the steps in `data/journeys.yaml`. Each
tour ends with a link to its example. Select the system name on the last
step to open its card. Hugo renders the steps and examples as ordinary
links for readers without JavaScript. A numbered link such as
`/#journey-rl-3` opens a step directly. Play tour advances every ten seconds
while the map is visible and leaves a paused map still. Stepping manually
or pausing the map stops playback. Opening a system from
the tour lets the visitor return to that step with Resume tour.

`assets/js/map-camera.js` handles zoom from 1× to 5× and dragging. Use the
wheel, pinch, zoom buttons or the `+`, `-` and `0` keys. Find system centers
the map on a name. Close the card with ×, Escape or a click on the
unlabeled map to restore the previous zoom and location. Another Escape
closes the full map. During a camera move, the glass briefly blurs and
labels switch once at the midpoint. Pausing disables these transitions.

`assets/js/map-cells.js` clips the weighted Voronoi regions as they drift.
Hover or focus a region to expand it slightly. The label follows a fraction
of its movement. Pause and Play ease the whole map to a stop or back to
speed over 400 ms. The map starts paused if the viewer prefers reduced
motion and stops drawing offscreen.

After a build, try `/#map-plans-access` for the Finance example. Follow the
connection to Permissions and use Back to check the original selection.
Try the arrow keys, Tab, Enter and Escape. Repeat on a narrow screen.
Run `npm run check` to verify the systems, connections, guide links and
motion. Run `node --test scripts/system-map.test.mjs` for the layout and motion tests.

## ASCII figures

The animated figures are drawn by `static/js/ascii.js`: each scene is a pure
function of time, in 7-bit ASCII. Place one with
`{{</* ascii scene="map" label="…" caption="…" */>}}`.

A figure too wide to shrink onto a phone names a second scene with `narrow=`,
which replaces it at 900px and below. The homepage hero does this: `orgwide`
reads left to right across the full width, and `org` tells the same story
stacked.

```bash
npm run ascii              # re-render the still frames after editing a scene
node scripts/render-ascii-stills.mjs org 4.2   # print one frame at t=4.2s
```

The still frames in `data/ascii.json` are what a page shows before JavaScript
runs. A reader who prefers reduced motion gets the same frame, drawn once.
