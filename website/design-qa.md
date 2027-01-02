# DeepORG benchmark design QA

- Source visual truth: `/Users/vr/.codex/generated_images/019ff70c-5f30-7de2-8e74-1bda446487da/exec-c71ea9f3-3722-4a83-88f9-a472ab2e8eee.png`
- Social-card visual reference: `/var/folders/05/mknp9cx51rx9lnrkmxrs39bw0000gp/T/codex-clipboard-de54b7b7-25a4-4c5b-b350-7e16513e188b.png` (2048 × 1136)
- Social-card implementation: `/Users/vr/src/graphjin/website/public/og/deeporg-og.png` (1200 × 630)
- Implementation route: `http://127.0.0.1:1313/benchmark/`
- Intended viewport: 864 CSS px wide, light theme, desktop state
- Source pixels: 864 × 1821
- Implementation screenshot: unavailable
- CSS size and density normalization: unavailable because the implementation could not be opened in a browser
- State: desktop, light theme, benchmark overview

## Full-view comparison evidence

The source visual was opened and inspected before implementation. The production Hugo render, deterministic DeepORG social-card render, Pagefind index, and generated-site assertions all complete. The managed environment still blocks both a local preview server and browser navigation to a local-file preview. Without a browser-rendered implementation screenshot, the required same-viewport comparison cannot be performed.

## Focused region comparison evidence

Blocked for the same reason. The intended focused checks are the hero score split, model comparison matrix, four-part pass contract, six task-family groups and icons, illustrative verified-answer flow, and final technical CTAs.

## Findings

- [P1] Browser-rendered visual evidence is unavailable.
  - Location: `/benchmark/` full page and responsive states.
  - Evidence: the Hugo server cannot bind to `127.0.0.1:1313`, elevated Chrome execution is denied, and the in-app browser rejects local-file navigation.
  - Impact: typography, spacing, color, icon rendering, horizontal overflow, and responsive behavior cannot be honestly accepted from source and static HTML alone.
  - Fix: explicitly allow a local Hugo preview server, capture the route at desktop and mobile widths in the in-app browser, then compare it with the selected source visual.

## Required fidelity surfaces

- Fonts and typography: blocked pending browser capture.
- Spacing and layout rhythm: blocked pending browser capture.
- Colors and visual tokens: blocked pending browser capture.
- Image and asset fidelity: the local Tabler webfont asset is present; rendered icon fidelity is blocked pending browser capture.
- Copy and content: statically verified against the selected design direction and benchmark YAML.
- Responsiveness and interactions: blocked pending browser capture.

## Comparison history

1. The selected 864 × 1821 source was inspected before implementation and remains the visual source of truth.
2. The original headless-Chrome social-card step aborted under the sandbox, and elevated execution was rejected by the managed runtime.
3. The card generator was replaced with a deterministic in-process renderer sourced from the same Hugo-ranked data. A clean `npm ci`, `npm run build`, and `npm run check` now pass, and `public/og/deeporg-og.png` was visually inspected at 1200 × 630.
4. Local preview startup still fails with `listen tcp 127.0.0.1:1313: bind: operation not permitted`.
5. A relative-file preview was rendered as a safer fallback, but the in-app browser blocks `file://` navigation by policy.
6. The full-page comparison therefore remains blocked rather than being accepted from static HTML or the social-card render alone.
7. The first 1200 × 630 card pass was rejected for heavy typography, crowded copy, and excessive metric framing. The generator was simplified to a sparse two-metric composition, switched to the freely licensed Inter font loaded from a pinned local package, and reduced to the active model, score, safety result, scope, and generation.
8. The selected page source and revised 1200 × 630 card were opened together for visual comparison. The card now follows the source's white editorial hierarchy, thin rules, restrained lime accent, and open spacing; this asset-level comparison does not replace the blocked browser QA for the full page.
9. Restored the source's full framing question—“Can an AI agent handle the questions an organization actually asks?”—and compared the regenerated card with the source in the same visual input. The full line fits without wrapping, clipping, or crowding at 1200 × 630.
10. Reworked the social card from a hero-and-metrics layout into the supplied performance-table direction. The 2048 × 1136 reference and 1200 × 630 implementation were opened in the same comparison input. The implementation preserves the reference's pale neutral canvas, large gray statement, generous header gap, model-column hierarchy, thin horizontal rules, regular-weight row labels, and selective bold results while adapting the content to DeepORG's live leader. No P0/P1/P2 card-level mismatches remain; the full-page browser QA remains independently blocked.
11. Updated the social-card title to “DeepORG Benchmark” and regenerated it against the current ranked model. The expanded title fits on one line with clear separation from the GraphJin wordmark and framing question.

## Final result

final result: blocked

## Homepage product tour

The five JPEGs in `static/assets/tour/` come from the production console and
live OpenAI gpt-6-luna runs against isolated SaaS Ops demo installations.
The customer data comes from the example. Each close-up uses the full
screenshot with a CSS crop. The site has no dependency on a running model.

### Reproducing the captures

Build the console and the CLI, then run `deeporg serve --demo` from an empty
directory with a configured model. Sign in as the demo operator. Use the dark
theme and one image pixel per CSS pixel. Wording and times can vary.

1. Ask “In one sentence, which three accounts have the highest monthly
   recurring revenue?” Check the name and amount against
   a separate query for the top three accounts ordered by
   descending `mrr_cents`. The demo declares USD in `agent.display_currency`.
   Check the table toggle. Capture the same conversation
   at 1200 × 810 and 412 × 915.
2. Create a watch called “Harborlight support” on open support tickets for
   Harborlight Systems. Have the agent summarize the delay and reply deadline
   in plain language with a UTC date and time. Wait for its notification and
   capture the Inbox at 412 × 780.
3. Ask “Mark ticket #2 about delayed webhooks at Harborlight Systems as urgent.”
   Verify that the preview affects one row and the ticket still has severity
   `high`. Leave the change pending. Capture the approval card at 1200 × 810
   and 412 × 915.

### Verification

On the built homepage, open `/#agent`. The three steps passed at 320, 390,
412, 600, 672, 673, 768, 1024, 1025, 1280 and 1440 CSS pixels. Each full-screen
view loaded the expected image, fit the viewport and returned focus to the
opener on Escape. Check the alert deadline, all three bar values, and both
approval buttons again after any crop change. Hugo checks source dimensions.

## Universal Documents walkthrough

The homepage link and the examples on /documents/ use the console at
`8d9ae1db3`. The captures use a local sample company, fictional assignments
and the screenshot of the approval from the homepage tour as a file attachment.
The document service returned the rows, calculated cells and saved reports.
The browser fixture marked chat as ready to show the cell menu and an unsent
question. No model response is pictured.

To refresh the examples, set up a fresh sample database with the user role.
Capture the document workspace at twice the CSS resolution in the light theme.

- Save the count of open tickets and a breakdown by severity. Resolve the
  high-priority ticket with ID 5 in the disposable sample and save again.
  Compare the snapshots. The open count goes from four to three.
- Add three next steps to an editable table with a gallery view. Put a chart
  of all tickets grouped by status underneath. Check for three open, one
  pending and six resolved. Capture the table, gallery and live report at
  1016 × 640 and 414 × 768 CSS pixels.
- In the capacity sheet, add five expected arrivals to the live count.
  Subtract that total from 12 in B6. Select B6, open Cell options, then
  choose Ask about B6 and capture the draft with the reference attached.
- On a saved report, set a weekday check at 9 am UTC for more than ten open
  tickets. Capture the settings and leave the schedule unsaved.

Check both homepage links, the three example controls, phone image selection,
Escape and keyboard focus, the alert settings on narrow screens and the copied
request. The homepage product tour uses the same controls and dialog.

## Shared Conversations walkthrough

The screenshots on /conversations/ show a real conversation in a local
installation with sample ticket data and two fictional users. Queue bot
and Incident bot both ran with OpenAI `gpt-6-luna`. The transcript and
the two panels are crops of the console at 1152 × 792 in the dark theme.

To refresh the screenshots, give both users the same read access to the
sample ticket source. Publish both bots to that account and add them
to the conversation. Ask Queue bot how many tickets are open and urgent.
Ask Incident bot for the title of the urgent open ticket. Check the counts
and title against the ticket rows, and open the conversation as each user
to verify that both can read the replies. Keep the initials and bot icons
visible on the left when capturing the thread. Open **People and bots**
and **Who can see this?** on the queue reply for the two panel captures.

## Blueprints walkthrough

The screenshots on `/blueprints/` are crops of the real console in its dark
theme. Use a disposable account with two fictional members admitted through
installation-signed access tokens. Give Maya the Dispatch bot and pinned
Dispatch check skill. Give Leo Finance review rights, the Finance bot and
its pinned Finance check skill.

1. Seed a queued south dispatch 1042 and a paid invoice 8111 linked to it.
2. Build a workflow under **My Blueprints**. Choose **Ask Finance about
   payment** and **Report the team’s verdict**. Review the question and
   expand **Check and recipients** and **Workflow steps** before capture.
3. Send the question. In Finance’s Inbox, verify the linked invoice,
   select **Check evidence** and expand **Private evidence and bot**.
   Capture the review before selecting **Share result**.
4. Choose **Recheck result** in Shipping’s Inbox and capture the verdict.
   Verify that Shipping’s response omits the private invoice number and
   the dispatch stays queued.

## Watches and Routines walkthrough

The `/watch/` screenshots are crops of a local console in its dark theme.
Use the bundled **Ticket SLA** Blueprint with a sample support table, a
Support bot and a pinned SLA review skill. Give the sample user read access
to the table and a time-limited watch set to `* * * * *` in UTC.

1. Start with two unresolved tickets. Set one deadline in the past and the
   other in the future. Set the monitor threshold to two, select the existing
   schedule and choose **Drafts only**. Capture the setup before review.
2. Preview and start the monitor. Expand **Latest results and requests**
   to capture the first reading of one breach, zero cases and the next check.
3. Give the second ticket a deadline just ahead of the next watch run. Wait
   for the scheduler. Check that the recorded tick opened one case, then
   capture the **Ticket SLA** notification in **Inbox**. Use **Open** to
   verify that it links to the running case.

## Bots and Skills walkthrough

The `/bots/` screenshots show the skill form, the saved bot details and a
live OpenAI `gpt-6-luna` reply in a local console with sample roastery data.

1. Seed coffee lot LOT-184 with a passed moisture check at 10.8% and a
   pending cupping check. Enter the **Lot release review** skill in Skills
   and capture the filled form before choosing **Add skill**.
2. Create **Roastery Quality** with the goal of helping the roastery team
   decide whether a lot is ready for release. Pin the skill and add
   “Can we release LOT-184?” as a conversation starter. Save the bot and
   capture its **Details**.
3. Choose **Start chat** and use the starter. Verify the hold decision,
   moisture reading and pending cupping against the sample records.
   Capture the answer with the per-turn skill badge visible, and check
   **Sources queried** for both the lot and quality-check tables.

## Permissions walkthrough

The `/permissions/` screenshots show the Permissions Agent in a disposable
console account using OpenAI `gpt-6-luna`. Give Casey a **Handoff reviewer**
profile with no eligible sources and publish **Ticket status** for ticket 42’s
status field. The report uses a fixed role with account-scoped reads.

1. In **People & access**, choose **Ask about access** and ask whether Casey
   can read the Ops source. Capture the answer with Casey’s profile and source
   eligibility visible.
2. Ask for one use of **Ticket status** within one hour for a shift handoff.
   Capture the review card with the recipient, scope, limits and approval
   action visible. Choose **Approve one view** and capture the confirmation.
3. In Casey’s **My access**, open the report and verify that it returns only
   the status field. Capture the private result with the use count visible.
   Confirm that the grant is exhausted and that ordinary ticket queries are
   still denied under the existing profile.

## Pulse walkthrough

The `/pulse/` screenshots follow one real approval in a disposable console
account. Seed dispatches 1042, 1043 and 1044 as queued. Save a metric for the
number of queued dispatches and verify the starting count is three.

1. With OpenAI `gpt-6-luna`, ask the agent to propose holding dispatch 1042
   for a label correction. Use the saved count with a target of two or fewer
   and ask for a check in one minute. Verify that the row stays queued while
   the approval is pending.
2. Open **Pulse**, expand **Why me?** and capture the attention card. Choose
   **Review in Inbox** and capture the proposed edit and projection before
   approving it.
3. Choose **Follow in Pulse** and wait for the scheduled check. Confirm that
   only dispatch 1042 changed and that the observed queue count was two.
   Capture the result with the approval, applied change and measured outcome.

## Roastery handoff walkthrough

The `/documents/` screenshots show a private handoff in a disposable console
with two demo teammates. Use OpenAI `gpt-6-luna`.

1. Ask the agent in a fresh private chat to create **Roastery shift handoff**
   with a **Next shift** note for LOT-184 and LOT-185 and a separate
   **Supervisor draft**. Verify that the reply links to revision 1.
2. Open the document workspace and choose **Edit in chat** from **Next shift**.
   With the **Edit once** selection attached, ask the agent to add the LOT-184
   cupping reminder. Confirm revision 2 contains the reminder and the
   supervisor draft retains its original text.
3. Choose **Share** in **Document tools**, enter the demo teammate’s email,
   and select **Viewer** and **Choose specific sections**. Select only **Next
   shift**, set the title to **Roastery next shift**, and choose **Preview
   access**. Confirm that the preview lists exactly that section.
4. Choose **Grant access**. In the recipient’s session, open **Shared with me**
   in **Documents** and verify **Roastery next shift** appears with one block,
   **Viewer** access and revision 2. Open it and capture the **Next shift** note
   with the cupping reminder. Check that the supervisor draft is absent.

## Homepage system map

Open `/#system-map` below the homepage hero and its ASCII figure. The
product tour follows the map. The shipping example opens at `/#map-hub`.

### Appearance

The smoked glass has muted teal and violet reflections. Fine contour lines
follow the folds in WebGL. Three waves with 16, 19 and 23 second
periods move the rim by up to 4.5% of the radius. The glass turns slowly
inside that boundary. The shared borders and dots move with the cells.
Labels stay upright and follow at most 28% of the movement of each site.

Check both themes at 320, 390, 768, 1024 and 1280 CSS pixels, including a
desktop height of 720 pixels. The overview should show 40 regions. Check
that the names and numbers fit, including the shorter names on phones.
The card floats over the left side on desktop and the bottom on phones.
The selected system stays visible beside or above the card. On short
screens, scroll the card and check that the × remains within reach.

### Interaction

- Click the hero illustration or anywhere on the inline map. Both should
  open `/#full-map` without selecting a system. The hero pause button and
  page scrolling over the inline map should still work.
- Hover or focus Blueprints. Four paths should lead to the systems linked
  from its examples. Pause the map and check that the points stop moving.
- Click a label or its surrounding cell. The map should zoom to that tile
  with all 40 regions intact. Switch to another label during the zoom,
  then reverse the move with Escape. Check for a brief blur during the
  move, sharp text at rest and no blank frames or abrupt jumps.
- Start Shipping tour. Go to GraphQL core, explore its card, then choose
  Resume tour. Check that the card and lit region both return to step four.
  Try both the homepage link and the Guided tours menu.
- Start the RL feedback loop. Play tour should advance every ten seconds,
  stop after the return to Practice worlds and offer Replay tour. Test the
  left and right arrows, the step markers and a reload at `/#journey-rl-3`.
  Verify that leaving the tour restores the previous map zoom and position.
- Start Permissions tour from both the page and the full map. Follow order
  1042 through Inbox and Approvals. At `/#journey-permissions-5`, open the
  Permissions card from its title and return to the same step. The example
  link should open the approval rules. Go back one step or replay the tour
  and check that the usual Explore button returns.
- On the last shipping step, Try this Blueprint should open the scheduled
  count example on the Blueprints page. Run a practice episode should open
  the environment quickstart at the end of the RL tour. Check both links
  in the static guide with JavaScript disabled as well.
- Zoom in with the wheel, pinch or buttons. More names should appear.
  Drag across several regions and release over a label. The map should
  stay in place without opening a card. Check the 500% limit and Reset.
  With the map focused, repeat using `+`, `-`, `0` and the arrow keys.
- Use Find system to center RL environment and open it. The card arrows
  should cycle through four examples. From Reward checks, follow Explore
  Evaluation. Browser Back should restore the reward explanation.
- Check that `/#systems-operations` zooms to Metrics. Follow Test an edit
  into Safe writes. An older saved link to `/#map-bots-engine` should
  still show the Data worker explanation.
- At 390px, find Metrics and press `0`, `+`, `+`. Metrics should stay
  visible and Enter should open it. Check that ×, Escape and tapping an
  unlabeled part of the map each restore the previous zoom and focus.
- In Blueprints, press the right arrow twice. Team decisions should appear
  at `/#map-plans-access`. Escape returns focus to Blueprints and a second
  Escape closes the full map and restores focus to the launch control.
- Pause the animation and resume it. Each change should take about 400 ms.
  Hovering while paused should still show a preview with the geometry fixed.
  With reduced motion enabled, the map should start still. It should also
  stop when offscreen or in a hidden tab.
  Start Play tour with the map paused. The steps should advance while the
  map stays still and its animation control continues to say Play.

The automated checks cover system counts, links, zoom and pan, the rim
against the glass surface, cell adjacency, area growth and pause timing.
