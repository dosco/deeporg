# Documents in DeepORG

In a saved web chat without a bot, ask “Create a document called Order status. Include a bar chart and a table of the number of orders by status, sorted by status.” The lead asks the data agent for an ordered result. The document agent binds both views to the same read. Open the revision from the reply or choose **Documents** to see your recent work.

**Save as document** on the latest answer requests a fresh check in the same conversation. The figures may have changed since the previous answer. To preserve reviewed figures, open the three-dot **Document tools** menu, choose **Save report**, give the report an optional name and choose **Save**. Markdown stays as written when live data changes. Keep changing figures in metrics, charts and tables.

## Find a document and follow changes

Open **Documents** in the user workspace. Search recent titles or document types, sort by title and filter by ownership or the presence of a maintenance policy. The directory includes up to 50 recent documents you own and up to 50 shared entries. A shared report opens only the granted capture. **New document** starts a private Markdown note. **Ask the agent** opens a private chat where you can request a report, spreadsheet or form.

Open a live document to follow the latest revision. Owners can see when the agent is editing or running a report. The strip in the header shows edits as pages and saved data as small charts. Hover or focus to preview a version or snapshot. Select it to read the document at that point in time. The controls stay at the top as you scroll. **Back to live** returns to the current document. Incoming saves leave a historical view or unsaved draft in place.

In private chat, try “Save a checkpoint called Dispatch review on Orders using its saved dates,” then “Compare the original Orders report with Dispatch review.” An explicit named save always records a point, even for unchanged results. The lead can compare revisions or compare two frozen reports. The service checks the document, sources, filters and data blocks before comparing saved figures. Different date windows are shown explicitly. A change in wording alone does not prevent a comparison.

## Add images and editable tables

Choose **New document** and start with a note or a table. On an existing page, choose **Add table** or **Add image** at the bottom or in **Document tools**. For an image, describe it in the alt text and add a caption if useful. Click the image for a larger preview or download. Use the section menu to replace or remove it.

An editable table stores its rows in the document. Click a value to edit it. Press Enter or click away to save text, numbers and dates. Press Escape to cancel. Changes create revisions, so you can revisit earlier values and files in version history. Query tables keep reading from connected sources. Editing a document table never updates those sources.

- Use **New row** to add an item. The **+** at the right of the column headings adds a field. Use the menu beside a field name to change its settings. Clear existing values before changing a field’s type.
- Choose a tag to apply it, or enter a new tag and choose a color. A person field accepts a display name or an exact teammate email. An email links to that account membership. Adding a name or email gives the person no access to the document.
- In an attachments cell, use **+** to add or remove files. Images open in a preview. PDF, CSV and plain text files are available to download. Images can be PNG, JPEG, GIF or WebP. Each save accepts up to 4 MiB of new files, with up to 12 files per cell. Older revisions retain their files.
- Choose a tab to switch views. Use the **+** beside the tabs to create a table or gallery with its own filter, sort order and visible fields. The filter icon edits that view. A column heading sorts temporarily. Search checks the visible fields. All views share the same rows. Hiding a field or filtering a view does not restrict access to the underlying records.

A table can have up to 24 fields, 500 rows and 16 views. The document’s 64 KiB limit includes rows, views and file descriptions. Uploaded bytes are stored separately. For a large dataset, use a query table with [cursor scrolling](#scrolling-and-live-updates).

## Keep one weekly report

Create a dated document once. Then ask in a private chat, “Update my weekly Orders report for the last completed week.” The lead finds the existing report and uses its saved queries and default filters. A follow-up like “Refresh that same report for the latest completed week” can use the previous reply’s document reference. The service checks ownership and the current revision on every refresh. Use the document panel to save or schedule a specific set of filter overrides.

Each saved set of results appears as a chart in the history strip. Reopening the link from an older reply shows that week’s figures. Changes to wording, formulas or layout create a revision under the same document ID. Ask explicitly for a separate document when you want another copy.

## Choose how agents maintain a document

Open the latest live revision as its owner. Choose the **Document tools** menu, then expand **Agent maintenance**. Describe the purpose, for example “Keep the weekly sales forecast current and preserve the signed decision.” The purpose gives the author context. Set enforceable limits with the controls below.

| Setting | Choices |
| --- | --- |
| Refresh reports | `manual` keeps refresh in the document panel. `chat` also allows the owner to refresh through the lead. `scheduled` also permits schedules that the owner confirms separately. |
| Agent edits | `disabled` leaves editing to people. `review` lets the owner request a draft and approve or reject it. `direct` lets an owner or editor request changes under their current permissions. |
| Protect blocks | Select blocks by stable ID. Agent edits must preserve their content, source definitions, bound controls and applicable reporting dates. Human editors retain their existing rights. |
| Automatic checkpoints | `always` records every chat or scheduled refresh. `on_change` reuses the latest matching checkpoint. |

Existing documents keep their previous behavior until an owner saves a policy. A policy change creates a revision. Any schedule tied to an earlier revision pauses on its next run. Save a report and confirm a schedule for the new revision. Restoring an old definition preserves the current policy. An agent cannot change its policy or grant access.

**Review** requires write approvals to be enabled and available to the owner. The proposal appears in the existing approval flow. Open the card to compare the exact changes. The private draft stays out of chat and Inbox receipts. Approval rechecks the owner, current permissions, reporting sources, sharing settings, policy and revision. A stale or expired proposal cannot advance the document. Approval and the new revision commit together. Approving a form design never submits the form.

### Which changes create a checkpoint

For a recurring weekly report, choose **When results, periods or checks change**. Two identical refreshes of the same week reuse one saved report. A new week creates a point even if the totals are identical. A late correction to either week in a rolling comparison creates a new point as well. The service checks the latest capture and its linked baseline with bounded reads. It does not scan the history. An intervening capture with different settings can cause another point to be saved.

The check includes the revision, dates, filter inputs, saved results, calculated sheets and metric check. It ignores execution timestamps and generated wording. Reused scheduled results skip duplicate recipient copies and alerts. The routine still records a receipt. To record a specific decision even when nothing changed, choose **Save report** and enter a name before saving. Select a version or snapshot and open **Sources and definitions** to see the origin and any affected block IDs. Revisions and captures from before this feature remain readable.

## What gets saved

| Action | Effect | Model calls |
| --- | --- | --- |
| Create or edit in chat | The document agent proposes one patch. The service checks the result and applies the document policy. A held edit waits for approval. | Lead and author, plus the data agent for new reads and optional prefetch for untargeted edits |
| Ask or edit from a selection | Attaches a whole document, block, cell or text range to the current chat. An edit applies to one message. | None until you send |
| Refresh a saved report in chat | Saves or reuses a private snapshot on the current revision. It also moves the document back into the recent list. | Lead only |
| Open or refresh in the panel | Runs each bound definition once in the same read transaction. The displayed end date is exclusive. | None |
| Change dates or filters | Reuses eligible results and reads the rest. The revision stays unchanged. | None |
| Edit live | Saves a burst of Markdown changes as one revision and shows other editors’ selections. | None |
| Edit spreadsheet cells | Recalculates on this device. In live mode, completing a cell edit saves the change automatically. Otherwise use **Save revision**. | None |
| Scroll a table | Reads the next page under the current filters. A saved report keeps the first page only. | None |
| Watch a view | A GraphQL subscription signals a change. The console refreshes the authorized results. | None |
| Submit a form | Previews a single insert or update and follows the current approval policy. | None |
| Save report | Checks the reviewed digest against a new read. Changed data requires review again. A match stores the verified rows and execution metadata under the revision. | None |
| Open a saved report | Rechecks current permissions and reads the frozen result from the private store. | None |
| Time travel | Inspects the saved definition or captured results without executing business queries or actions. | None |
| Restore as new revision | Checks the historical definition against current permissions, runs a fresh preview and appends a revision. | None |
| Compare completed periods | Reads both periods in one transaction and links the two frozen results. | None |
| Compare with current data | Runs the same revision, dates and filter inputs alongside the saved report. | None |

Choosing **Previous** in the live document runs the earlier revision’s queries against current data. Select a saved report to see historical figures. **Execution details and queries** shows the queries, result sizes, execution ID and timing, and your own originating chat run for agent edits. The console lists up to 50 recent documents you own, 50 recent shares and the newest 100 saved reports per document you own. Time travel can reach older reports.

## Step through document history

As the owner, use the strip at the top of the document. Each page represents an edit to the text or settings. A small chart represents a data snapshot, which keeps the figures, filters and calculated values from a saved report. One version can have several snapshots.

Hover near either edge to move through a long history. The closer you get to the edge, the faster it scrolls. Move to the middle to stop. You can also swipe, use a trackpad or focus the strip and use the arrow keys. Click a page or chart, tap it or press Enter to open it. On long histories, choose the version number to jump directly to a specific edit. Live updates pause while you browse.

Choose **Compare** to see two edits or two snapshots side by side. The earlier one appears on the left. Select another page or chart of the same kind to compare it with the original selection. Sections line up across renames and removals. Toggle **Compare** off to read the selected point alone, or choose **Back to live** to leave history in one step. In a spreadsheet section, use **Cell** to compare formulas, formatting, recorded values and errors. Click an input cell to follow the calculation. Open **Sources and definitions** for queries and recorded rows. History checks current access and reads saved evidence without running business queries or recalculating formulas. Transient keystrokes, uncaptured refreshes and individual database writes are outside this history.

To return to an earlier definition, select its page and choose **Restore**. Review the warning and confirm the new revision number. This preserves later edits in history and keeps all frozen reports intact. The service runs the restored queries with current permissions. It never submits a form or replays a past approval. Current live collaborators see the new revision. If the head changes, reopen history and review the change first.

## Compare reports and investigate changes

Select a data snapshot, choose **Open report** and open the **Document tools** menu. Choose **Compare with current data** for a fresh read using the original revision, period and filters. **Compare with another saved report** uses two frozen captures without reading the business database. The revision and filters must match. Different dates are accepted only for a pair linked by a rolling run, with the earlier period first. The first report is the baseline. You can choose an earlier or later capture for the second report. Check the two timestamps.

**What changed** shows each metric’s second value minus the baseline. The server subtracts the exact decimal values. The formula engine divides this difference by the absolute baseline and multiplies by 100. For example, a move from −200 to −175 is a 12.5% increase. A zero baseline leaves the percentage unavailable. Missing numbers and partial results cannot trigger a percentage match. Tables and charts count additions and removals across the displayed columns. Reordering rows has no effect. Changing a row counts as one removal and one addition. Duplicate rows count separately. Query limits restrict comparisons to the visible page. A sheet shows the number of changed cells and up to ten addresses. The view flags formula errors.

For a forecast and a budget in separate documents, open **Compare metrics across documents**. Pick the forecast metric, the other document, its saved report and the budget metric. The difference is budget minus forecast. You must own both reports. Verify the dates, currency, units and definitions before interpreting the difference. This comparison does no currency conversion or unit matching.

From a personal web chat, choose **Ask about change** on one block and ask a question. **Save comparison and ask** first verifies the current data against the displayed digest and saves a private capture. If the data changed, compare again. Both references stay attached to the private conversation. **Open selection** reopens the same evidence. The lead receives the selected figures, relevant filters and dates, and bounded samples for a table or chart. It can request additional current facts through the read-only data agent. A comparison never authorizes an edit or a business action.

### Rolling periods

Open a saved report on the latest revision that uses `$from` and `$to`. Choose **Compare completed periods**, select a period and choose **Save both periods**. Open **Compare with preceding period** on the result to see the differences and ask about them in private chat.

You can choose yesterday, the last business day, week, month, quarter or year, or the last fiscal quarter or fiscal year. The reporting calendar supplies the start of the week, fiscal year start, workdays and holidays. For example, on a Monday after a Friday holiday, the last two business days may be Wednesday and Thursday. Dates use an inclusive start and exclusive end. Manual date inputs still cover at most 31 days.

Both periods use the same revision, filters and database transaction. A weekly refresh checks both weeks for corrections. If the newest capture matches the preceding week’s dates, revision, filters, results, calculated cells, calendar period and time zone, the service reuses it as the baseline. It then writes just one new capture. If the numbers changed, the service records a corrected baseline alongside the new week and leaves the original intact. An undated query runs once across the two periods. Time travel preserves what a particular run saw. Each period keeps its own result limits. Both reads share a 15-second deadline. Only date-bound blocks contribute to the rolling comparison. A report share gives the recipient just that capture. The paired report, schedule, checks and private findings stay private.

## Schedule a saved report

Open a saved report from the current revision. In the **Document tools** menu, choose **Schedule this report**, select a day, time and time zone, then choose **Save schedule**. Use **Watches** to pause, resume or delete the schedule. Saving again updates the schedule for that saved report.

**Saved dates** is the default. Each run uses the saved dates and filters. For example, a May report still covers May in June, including corrections entered since the last run. The engine runs the reads together under your current membership and appends a snapshot to the same document. Open it from the routine thread or the history strip. The refresh requires no model calls. Sharing the original report once leaves future runs private.

For a private report with saved dates and no conditions, use **End date and time** to limit how long it runs. The deadline uses your device’s time zone. Open **My access** to see the deadline or pause the work early. Editing the deadline requires the current schedule revision. The worker checks the deadline and revision before running or delivering queued work. If the next scheduled time falls at or after the deadline, the editor shows that there are no runs before the schedule ends. Upgrade all workers before relying on the deadline.

To send every new report to teammates, enter their account emails or membership IDs in **Schedule this report**. Each teammate gets a read-only copy of the current period in **Inbox**, even when your alert condition is quiet. Access is checked at setup, delivery and opening. The owner keeps the private investigation, thread and alerts. Removing a recipient or deleting the schedule closes earlier Inbox links. Pausing stops future runs. Separate document shares remain in place.

In a private chat, ask “When does my Orders report run?” or “Move my saved Orders report to weekdays at 9 am Vancouver time.” You can also ask to create, pause or resume a schedule. Choose **Review schedule** to check the saved report, time zone, conditions and recipients before confirming. If someone has changed the schedule since the proposal, reopen the report and review the latest settings.

For a weekly decline alert, set **Reporting period** to **Last week**, repeat every Monday and select a time zone. Choose the revenue metric under **Notify me**, then **Down by more than (%)** and enter `10`. Each run compares the last full week with the preceding week, using the scheduled instant in that time zone even if delivery is delayed. A decline of exactly 10% stays quiet. The threshold uses the unrounded decimal comparison. **Up by more than (%)** checks the opposite direction. Both require a nonnegative threshold. A zero baseline yields an unavailable check and a notification. The agent investigates only if enabled and the condition matches.

Only the owner can schedule a report. The next run pauses the schedule if someone changes the document or the owner loses access. A routine can continue through its own authorized note and cell updates. Review the new revision and save a new report to schedule it. Removing the owner’s account membership stops delivery. A later membership cannot take over the schedule.

### Follow up on a decision

Record the decision as a Markdown note in the document before saving the baseline. For example, record “Keep discounts on hold until sales recover.” In **Schedule this report**, choose the revenue metric under **Notify me**, choose **Below** and set the threshold in the metric’s own units. Choose that note under **Decision to review**.

By default the engine saves every run. An owner can choose to reuse unchanged checkpoints. A metric rule sends an Inbox notification on a match or an unavailable check. **Above** and **Below** are strict comparisons against the threshold each time. **Differs from this report** compares against the original baseline every time. For rolling dates, **Differs from preceding period** uses the previous window of that run. These are repeating checks. A continuing match alerts again.

**Ask the agent to investigate or update the document when the condition is met** is optional. A private investigation uses the existing lead and model budget only on a match. The lead gets the selected metric, any linked decision text, and up to three changed chart or table samples from those two executions. By default it uses only the reports. Enable **Let the agent check current data I can access for a breakdown** to allow a fresh read under your current permissions. The finding stays private to you and is hidden if your access or installation configuration changes. If the agent is unavailable, the owner can still open the report and see the computed outcome. The private findings section belongs to that saved run. It never changes the shared document, submits a form or changes who can see a report. **Compare with baseline** opens the exact pair. The owner can use private chat for deeper investigation.

### Update notes and spreadsheet inputs together

1. Open a private document. Give each Markdown note a clear title such as **Dispatch summary** or **Next check**. Keep the signed decision in a separate block. In **Agent maintenance**, allow scheduled refreshes and choose owner approval or direct edits.
2. Save a report. In **Schedule this report**, pick a metric and a condition, enable investigation or updates and leave recipients empty. Under **Update this document**, check each note to replace. Choose **Add cell** for each spreadsheet input. You can select up to 32 targets across sheets and notes, including up to eight notes.
3. Choose what each input receives from the same frozen comparison. For example, map the baseline order count to A1 and the current count to B1. Keep `=B1-A1` in C1. An input can also receive the signed change or relative change. The latter divides the difference by the absolute baseline and writes 0.1 for a 10% increase. Use percent formatting to display it.
4. Confirm the schedule. When the condition matches, all changes go into one revision or one proposal. The approval card shows changed cells by address. Check the before and proposed values, then approve or reject the whole edit.

Only empty cells or local numeric inputs from A1 through Z100 can receive a value. The service fills these from the saved comparison and recalculates the affected sheets with the existing formula engine. Formulas, text, checkboxes, formats, source bindings, controls, protected blocks and the linked decision stay intact. Cell-only runs need no model. For notes, the lead asks the document agent for one draft covering all selected notes. The service appends verified figures and reporting dates. Keep live investigations in private findings.

An undefined relative change, invalid calculation or incomplete draft leaves the entire document unchanged. The saved report remains available. Under `on_change` an unchanged successful check skips the models and reuses the checkpoint. A failed draft can retry. Scheduled reports keep the original template and frozen inputs. Each resulting revision links to its evidence.

The service rechecks the owner’s grant, audience, schedule, maintenance policy, revision and latest evidence before applying a proposal. A paused schedule or newer report invalidates pending approval. Sharing the document or making an unrelated edit stops scheduled changes on the next run. To change the target list after the routine has saved a revision, save a new report on the latest revision and schedule it. Pause the old schedule in **Watches**.

The existing `gj_watch` document delivery accepts `report.rule.updates`. A block alone selects a Markdown note. A cell also requires a value of `before`, `after`, `delta` or `rate`. Existing single-note schedules using `maintain` still work. Supply only one of these forms. An example rule follows.

```json
{
  "metric": "orders",
  "operator": "changed",
  "investigate": true,
  "updates": [
    {"block": "summary"},
    {"block": "next_check"},
    {"block": "order_log", "cell": "A1", "value": "before"},
    {"block": "order_log", "cell": "B1", "value": "after"},
    {"block": "variance", "cell": "A1", "value": "delta"}
  ]
}
```

### Replay a maintenance rule before saving it

Open a private saved report. In the **Document tools** menu, choose **Schedule this report**. Set a metric condition, enable updates and select notes or cells. Open **Replay history** before saving the schedule.

1. For fixed dates, choose a replay baseline and up to eight later checkpoints. You can use an earlier baseline to test a new rule on past results. Saving the schedule still uses the report you opened. For rolling dates, each checkpoint must have its own saved preceding period for the chosen calendar window and time zone. Use **Compare completed periods** to save a pair when needed.
2. Select **Run replay**. The service checks the proposed rule against the saved results in chronological order. It reads no current business rows and makes no model calls. Expand a checkpoint to see why the condition matched, cleared or could not be evaluated, which local inputs would change and which formulas would yield different results. The preview shows up to 32 changed formula results and counts any others.
3. A match shows whether the owner would need to approve the batch or it could save automatically. For notes, choose **Preview note draft** on one match to run the lead and document author under the normal model budget. The preview includes the verified figures and reporting dates. A real run generates its own wording.
4. Adjust the rule to try another comparison. Changes to the rule or selection discard previous results. **Save schedule** is a separate action. Replay never creates a watch, report, revision, message or approval, and cannot approve a pending edit. The usual model usage accounting applies to requested drafts.

Each example tests the current document and permissions independently. Replay does not assume an earlier proposed edit was approved. With `on_change` it flags repeated comparisons within the chosen sample that could reuse a successful checkpoint. The sample tests recorded observations, not the dates when a hypothetical cron schedule would have fired. Earlier revisions are usable when their query definitions, metric binding and filters match. For fixed dates the periods must also match. Rolling comparisons use the exact recorded pair, including corrections to the earlier period.

The `replay` action on the document endpoint takes the saved report's `id`, `revision` and `capture`. In `replay` supply `head` and `expected` from the latest history response (`head` and `schedule.version`), `timezone`, the proposed `rule` and `captures`. Optional `baseline` selects an earlier fixed-date comparison. With `rolling` the service locates the preceding period itself. Use `draft: true` with exactly one capture for a note draft. Callers cannot supply query results, text to insert or an approval decision.

## Sharing and collaboration

Documents start private. As in [shared conversations](IDENTITY.md#who-sees-what-in-a-conversation), joining lets you participate. Each person keeps their own data permissions. Suppose you and Sam share a dispatch note and an order count. You also have a discounts table that uses a separate query. If Sam cannot read discounts, you can both edit the note and see the count. Only you see the table.

Open **Document tools** → **Share** on the current revision. Enter a teammate’s local email or membership ID in the active account and choose their role. Only the owner can grant or revoke access. Bots cannot change the audience.

| Access | What your teammate can do |
| --- | --- |
| Viewer | Read permitted sections starting at this revision, change filters, page through tables and watch live results. |
| Editor | Also save changes and submit visible forms under their own permissions and approval rules. Editors who see part of the document can edit existing notes, cells, records and eligible titles. They can also ask the bot to edit a visible note, local spreadsheet or existing table cells. Changing the layout, data bindings or attachments requires a full view. |
| Saved report | Open one frozen report using **Share report**. The entire report must pass access checks. A report grant excludes query definitions, live reads, actions, other reports and chat history. |

Use **Preview access** to check which sections the person can open today. The preview gives them no access. By default, sharing a live document includes future sections the person can read. To set a narrower limit, turn on **Choose specific sections** and include any filters those sections need. You can give this view a separate title. Select **Grant access** to share. The person can find the document in **Documents**.

Choose **Who can see this?** in a section’s menu. The owner can check the current readers of that section at this revision. A collaborator sees how access works without getting the owner’s invitation list. Checking a saved report shows its own audience.

A document can have up to 47 recipients in addition to its owner. Scheduled delivery still allows up to 12 recipients. A new grant replaces that person's earlier access, including any report grant. **Revoke** removes it. A live grant excludes revisions before the grant, saved reports and the author's conversation. A selection excludes new sections and stops following a section if it is removed and recreated, restored, rewritten using the wider document or bound to different data. An isolated chat edit to an existing note, table cell or local sheet keeps the section’s current audience. Review and share again to include those changes.

### How the service decides which sections to show

- The [service](../serv/document_sections.go) checks the owner and recipient each time. For a live metric, chart or table it checks the complete query, including filters and ordering. If two sections need different permissions, use separate queries. A shared query that requires a restricted field can hide both sections.
- The server sends only the allowed sections, controls, results and associated files. A limited view uses **Shared document** or the owner's chosen title. It omits query text, unused result fields and revision origin. When no sections are available, the document disappears from the list.
- An independent note can stay shared when someone adds a restricted query later. Text, cells or files created alongside source data can contain derived information. They still require access to the document's source history, even after a table is removed. Verified live results can appear without the original heading.
- A bot can read discounts and write a summary without adding a discounts table. Interactive drafts keep the recorded database reads from that turn and verified earlier turns, including reads used only for prose. If DeepORG cannot verify a private chat's inputs for a shared edit, it stops the save. Start a fresh chat from the section you want to edit.
- Private drafts with unverified inputs and pre-release revisions without a record of verification stay available to the owner alone. **Share** explains the restriction. It also applies to saved reports and scheduled copies. Renaming, approving or editing the draft preserves the restriction. To share again, restore a verified revision or start a new document. A restored revision does not give a teammate access to private history.
- Check written notes and files before sharing. DeepORG cannot tell where a person got text they typed or pasted, or recall copies someone already received. Selecting a section can only narrow access. It never grants access to a business source.

### Real-time editing and live cursors

Have two members of the same account open the shared document. On its latest revision, **Live** indicates a connected editing session. The owner or an editor can choose **Edit live** beside a Markdown note. Teammates see a colored caret and selection in the note. A spreadsheet selection highlights the cell and shows its address by the member label. Viewers can follow along. An owner viewing history can still see incoming activity. The selected version stays in view. Report-only recipients do not join a session.

The console saves a note 280 ms after typing pauses, waits for text composition to finish and queues typing that continues during a save. A note must contain some text. Use **Done editing** to return to the formatted view. Live spreadsheets send the changed cells and formats after entry, paste, formatting or fill. Review the live indicator before editing. Once the owner shares a document, the latest revision keeps live mode even if recipients are later removed. Form inputs stay local when a peer edits another block. A new revision requires a fresh review before submission. Changing the form definition clears its draft.

Human and agent changes use the same [merge rules](../agent/document_merge.go). The server reads intervening revisions in batches of up to eight and checks each revision. It queues competing saves per document while validating and committing the merged result. People can keep typing while a bot drafts a change.

- A note title and its body can change independently. Each burst claims the span between its first and last changed Unicode code points. Edits in separate spans merge. Distinct insertions at the same boundary follow server commit order. Replacing overlapping text requires review.
- Changes to different cells on the same sheet merge. A cell and its number format belong together. Rebinding a source, making conflicting changes to the same form or changing dependent views can block a merge. The server recalculates formulas on the merged sheet.
- Concurrent structural changes, or a gap of more than 32 revisions, require a fresh edit. After a conflict, copy the local draft before discarding it and reapplying the changes against the latest version. An unconfirmed write is never replayed automatically. Loss of access clears the open view.

The [presence stream](../serv/document_presence.go) sends a revision number, the receiving tab's session token and current positions with membership IDs for sections the recipient can see. Owners also receive the latest capture ID and any active agent phase on this service instance. It never sends note contents, selected text, cell values or queries. The client fetches each changed document through an authorized live read with that tab's filters. Autosaves use normal document previews and can rerun bound business queries. Each saved burst creates a retained revision. This version has no history compaction.

Positions live in the serving process and expire after nine seconds without a refresh. Sessions close with the stream. A room permits four tabs per membership and 48 connections per document, with 1,024 connections per service instance. Route participants in the same document and their cursor requests to one instance for shared cursors. The server also rechecks the durable head every two seconds for changes from other instances. A disconnected tab reconnects and fetches any newer head. There is no durable offline editing queue.

The [managed SQLite store](../serv/managed_artifacts.go) uses WAL, one connection and a five-second busy timeout. If you supply your own SQLite pool, configure a busy timeout on each connection at creation. During stress testing, a new connection with no timeout occasionally failed to read the membership table during a concurrent commit. DeepORG denied the edit. Reopen the document and retry if this happens. The service retries explicit SQLite lock errors and still requires a successful permission check.

## Document conversations

Open **Documents** in a personal web chat and choose a live document. Finish any pending edits before attaching a selection.

- Choose **Attach whole document** to discuss the page in read-only mode. From the document workspace, **Document tools** → **Ask privately about document** opens a new personal chat.
- Choose **Attach section** to reference an individual table, chart, image or note. In the document workspace, use **Ask privately** in the section menu. To request a scoped change, choose **Edit in chat**.
- Click a spreadsheet cell such as A3, then choose **Ask about A3** or **Edit A3 in chat**. Try “How did we get this number?” followed by “What if the second input doubled?”
- On a note, choose **Select text**, highlight part of the Markdown source, then choose **Ask about text** or **Edit selection**. The source lets you distinguish repeated phrases and select across lines.

**Ask privately** keeps the selection attached for read-only follow-ups until you remove it, change selections or switch chats. **Edit once** permits one message to change the selection. Your chat stays private. People who can read the updated section can see saved changes. An editor with a limited view can ask about any visible section and request edits to a visible note, local spreadsheet or editable table. For tables, the bot can update existing values. Changes to rows, columns, views, people or attachments still use the table controls. For these edits the writer receives the original instruction and one section. It cannot use the rest of the page, earlier chat text, new queries or the form catalog to draft the change. Describe the complete change in the request. The owner’s agent editing rules still apply. A cell edit can change just that cell and its format. For a text edit the service inserts the proposed replacement between the original prefix and suffix. Editing a form changes its design. Submitting it still requires the normal action and approval flow.

The composer shows a short preview. A reply can show the opening sections of a document, a few rows, an image, or just the text or cell you selected. Opening a preview checks your current access again. The agent receives image descriptions and file metadata only.

From a reply, **Open selection** returns to the original revision and location with the same dates and filters. **Ask again** attaches it in read-only mode. **Open document** opens the resulting revision after a successful edit. The revision fixes the document layout and formulas. Each turn reads current data, so figures can change. To discuss two frozen reports, use [a report comparison](#compare-reports-and-investigate-changes). Single frozen reports, bot chats, tasks and Inbox conversations do not accept these attachments.

### Request and context

Send a location with the instruction to `POST /api/v1/agent` in an existing private thread.

```json
{
  "thread_id": "123",
  "instruction": "How is this calculated?",
  "document_selection": {
    "id": "document-id",
    "revision": 3,
    "block": "plan",
    "cell": "A3"
  }
}
```

Set `whole` to true and omit `block`, `cell`, text offsets and `edit` for a whole live document. Otherwise, omit `cell` to select a whole block. For text, supply `start` (inclusive) and `end` (exclusive) instead of `cell`. Count Unicode code points in the Markdown source after normalizing CRLF and CR to LF. Set `edit` to true to permit an edit. Pass the view's `inputs` and `period` to reproduce its filters. A recipient includes `grant` from `access.grant` when attaching a share. Follow-ups can reuse the returned `document_selection` with its opaque `binding`. Clear `edit` for questions.

The service resolves the selection against the saved revision and checks the caller's current permissions. A whole-document question includes only sections visible to the reader. A change in access can make an earlier selection or reply unavailable. A question about a section runs only that section’s data definition. Cell context includes the raw input or formula, computed value, format, any error and up to 32 directly referenced cell values from the formula engine. Chart and query table context includes up to ten rows of displayed fields. Editable table context includes up to 30 rows. Large sections may be shortened or omitted from whole-document answers. A partial sample cannot establish totals. Selection context is limited to 48 KiB. Only replies for the same authorized location and filters can supply earlier selection answers to the lead. See [identity checks](IDENTITY.md) and the [service tests](../serv/document_chat_test.go).

## Compare plans

Use **Add Compare plans** in a live document to test which registered actions can meet several limits together. For a PCB inspection plan, choose **Queued panels** with an upper limit of 44 and **Inspection time** with an upper limit of 90 minutes. Set the queue preference to **Minimize**. Save the criteria, set **Reserve for Inspection time** to 20 minutes, and choose **Compare plans**. If the best qualifying inspection workload needs 80 minutes, the block shows that the requested reserve requires a 100-minute shift or that the current shift can reserve at most 10 minutes.

Select one to four active saved count or integer-sum metrics from one SQL source. A limit is inclusive. A preference ranks plans that meet all limits, with earlier preferences taking priority. A reserve uses the metric's stored units and moves its effective limit inward. For example, reserving 20 minutes against a ceiling of 90 leaves a ceiling of 70 for the tested assignments. **Capacity and limit details** shows how much one limit could move while the others stay fixed and, when available, the plan that demonstrates that result.

A roastery can set minimum morning and afternoon batch weights and maximize the morning load. An accounting team can set a floor of zero on the matched balance and a minimum number of reconciled entries. The balance floor still applies if the team also chooses **Minimize**.

The document revision saves the metric revision IDs, limits, preferences and default reserves. Each reader can try different reserves in their own view and run the comparison again against current data. These trial inputs and results stay in the open view. Frozen reports retain the criteria and link readers back to the live document for a fresh comparison. Choose **Edit plan criteria** to revise the saved inputs or replace a retired metric.

Sharing a document doesn't grant access to its saved metrics or source. Collaborators need access to the same metric revisions, such as published definitions available to both people. The service uses the reader's current authorization to discover the eligible assignments, so collaborators can see different results. A reader who cannot resolve the pinned definitions sees only the other sections they can access.

The comparison runs GraphJin Core's deterministic planner on a fresh snapshot. Trials roll back and cannot reserve capacity, submit approvals or apply a plan. The block reports a limited search as unknown. See [joint planning setup and limits](FEASIBILITY.md) for rollback-safe tables, registered actions and supported sources.

### Compare plans API

Use the regular document create or edit API with a block shaped like this.

```json
{
  "id": "inspection_plan",
  "kind": "compare_plans",
  "title": "Can we accept a rush job?",
  "plan": {
    "measures": [
      {"metric_id": "QUEUE_REVISION", "op": "lte", "value": "44", "prefer": "min"},
      {"metric_id": "TIME_REVISION", "op": "lte", "value": "90", "reserve": "20"}
    ]
  }
}
```

- POST `{"action":"plan_metrics","id":"DOCUMENT","revision":2}` from the unfiltered editor to list eligible saved metric revisions. Include `"block":"inspection_plan"` to look up just that visible block's metric names and units.
- POST `{"action":"compare_plans","id":"DOCUMENT","revision":2,"block":"inspection_plan","reserves":{"TIME_REVISION":"10"}}` to calculate a preview for the current revision. Omit a reserve override to use the saved value. Use an empty string to clear a saved reserve for this run. Metric bounds and reserves are decimal strings. Only a saved metric with a bound accepts a reserve.
- A feasible response includes the pinned criteria's baseline, the projected metrics and the selected plan or unchanged baseline. Other feasible trade-offs and plans that witness a limit are referenced by name. The response includes action names and authorized record keys as strings. An incomplete search does not return a partial recommendation.
- The service tests exercise ordinary document commands and the real Core planner using review workloads, coffee roasting, PCB inspection and ledger reconciliation. Run `go test ./serv -run '^TestDocumentPlan'` and, from `serv/web`, `npm test -- src/pages/DocumentPlans.test.jsx src/pages/DocumentSheet.test.jsx`.

## Interactive controls

In a saved chat, try “Create a private document called Order lookup. Start with a Status dropdown offering open and closed, initially open. Add a metric called Matching orders that counts orders with the selected status.”

Changing Status adjusts your current view. Ask in chat to make a different status the saved default. To preserve a particular view, save a report. Its inputs are read-only. **Compare with current data** reruns the report with those same values.

The [regional sales example](../serv/testdata/documents/region-sales.json) combines a date range and a Region dropdown. It uses three definitions for four views. Changing Region updates the regional total and the shared daily result behind both the chart and table. The total across all regions depends only on dates. Changing the dates updates all three definitions.

### Binding a control

Each control is a block. The title labels the input. Its variable identifies a declared scalar used in one or more root `where` filters. The [binding checks](../agent/document_controls.go) require one control per variable and reject unused controls, duplicate choices, unknown overrides and type mismatches. Only controls can provide inputs, only definitions can read those inputs, and views consume results. This structure prevents cycles.

```json
{
  "id": "region",
  "kind": "control",
  "title": "Region",
  "control": {
    "type": "select",
    "variable": "filter_region",
    "options": ["Southwest", "East"],
    "default": "Southwest"
  }
}
```

| Control type | GraphQL declaration | Allowed values |
| --- | --- | --- |
| `select` | `String` | One of up to 50 distinct nonempty strings |
| `text` | `String` | Free text up to 256 UTF-8 bytes |
| `integer` | `Int` | A signed 32-bit whole number |
| `number` | `Float` | A finite JSON number |
| `checkbox` | `Boolean` | JSON `true` or `false` |

Use at most 16 controls. Variable names start with `filter_` followed by a lowercase letter and up to 39 lowercase letters, digits or underscores. The manual date range uses `from` and `to` together and spans 1–31 days. Controls provide typed query arguments. They cannot select tables, supply query text or override identity variables.

The data agent runs a read with the initial values. The service records only the variables the read consumed, including scalar GraphQL defaults when a separate value was omitted. The author sees the filter names, types and initial values alongside the available fields. It refers to sources by short names local to the draft. The service resolves these to the original immutable definitions before validating the revision. The decision model receives the user's instruction and block summaries. The service excludes control defaults, options and rows from those summaries.

### Refresh and cache behavior

The console waits 250 ms after the last change and cancels superseded requests. Until the read succeeds it labels the previous results and disables saving. A failure leaves the previous results for reference. Loss of access clears the view.

The [server cache](../serv/document_cache.go) holds at most 64 results and 8 MiB of encoded data per service. Entries are reusable for 30 seconds from the original read. A hit does not extend that window. Keys include the runtime, account, membership, policy revision, namespace, role, label, source, document revision, definition and only the inputs used by that definition. Every request checks ownership, access and query evidence again.

A control change can combine cached results with new reads. Each reused view shows the original read time. Results can reflect different moments. The cache does not track external database writes. Use **Refresh** for a consistent new read across definitions. It replaces the revision's cached results, including older input combinations. A cold cache, a different replica or expiry can cause additional reads.

**Save report** bypasses the cache and verifies the digest of the revision, dates, inputs and data. A different input requires review even when it produced identical rows. A changed result returns HTTP 409. Refresh and review it before saving again.

## Spreadsheets

Try “Keep my order chart and table. Add a Demand plan spreadsheet using the same live order counts. Name the count column Volumes. Set B1 to 25% growth. In B2 total Volumes and in B3 apply that growth, rounding up to whole orders.”

Select a cell and type, double-click it or edit the formula bar. Press Enter to apply the value or Escape to cancel. Arrow keys move between cells. Copy the current cell, paste a tab-separated rectangle, or use **Fill down** to copy the selected cell into the next row. Relative references move with a fill. Dollar signs pin rows and columns. Pasted formulas keep their written references. Available formats are number, integer, percent, US dollars and date.

Calculations use the current authorized rows in memory. They work offline after opening the sheet. Live mode automatically saves committed cell changes. In manual mode, use **Save revision**. Saving requires a connection, checks the current revision and previews the saved reads. The edit affects only the document. **Discard changes** restores the saved cells. A conflict leaves the unsaved draft visible. Older revisions and frozen reports are read-only.

### Example and API

The [order forecast fixture](../serv/testdata/documents/order-forecast.json) binds a spreadsheet and a table to one ordered read. Its two named columns are `Statuses` and `Volumes`. The formula `=SUMIF(Statuses,B1,Volumes)` selects by status. The position of a row can change without affecting this calculation. A search or sort in **Query ranges** affects the preview only. Formulas see all returned rows, including any query limit. Use a database aggregate for full totals over large datasets.

A `spreadsheet` block has a title and a `sheet` object containing `cells`, optional `formats` and optional `ranges`. Local cells are JSON numbers, booleans, strings or formulas beginning with `=`. For a query-backed sheet, set `source` on the block and map each range name to a field key on that source. Query strings are always data. They cannot supply formulas. The source and fields are resolved and authorized through the same path as a chart or table.

To change the growth rate to 50% and preserve everything else, send this sparse patch.

```json
{
  "action": "edit",
  "id": "document-id-from-the-reply",
  "revision": 1,
  "patch": {
    "sheets": [{ "id": "forecast", "cells": { "B2": 0.5 }, "formats": { "B2": "percent" } }]
  }
}
```

Set an address to `null` in `cells` to clear its contents. Set a format to `general` to remove it. To change a binding, replace the full block with `put`. Save receipts summarize changed cells and show small edits, omitting query results, unrelated cells and free text. The document prefetch model sees block summaries only.

### Formula support and limits

The [formula evaluator](../agent/document_formula.mjs) runs in the browser and in the [existing Goja runtime](../agent/document_formula.go) on the server. It adds no packages. A fixed parser reads the formula as data. There are no network, script, clock, random or write functions. A frozen report stores the server-calculated values and cell errors with the input cells, formulas and source rows. Its digest covers the calculated output.

- Use A1 through Z100, up to 512 populated cells, 512 bytes per string and 16 named columns from one source per spreadsheet. Names are case-insensitive and contain 2–32 letters or underscores, starting with a letter. Dates use numeric serials with the 1899-12-30 UTC epoch. Numbers use floating-point arithmetic.
- Use `+ - * / ^ %`, comparisons, `&`, quoted text, booleans, cell references such as `$B$2` and rectangular ranges such as `A2:A9`.
- Aggregate functions include `SUM`, `AVERAGE`, `MIN`, `MAX`, `MEDIAN`, `COUNT`, `COUNTA`, `PRODUCT`, `SUMPRODUCT`, `SUMIF`, `AVERAGEIF` and `COUNTIF`. Criteria support equality and comparison operators.
- Other functions include `IF`, `IFERROR`, `AND`, `OR`, `NOT`, `TRUE`, `FALSE`, `ISNUMBER`, `ISBLANK`, `ROUND`, `ROUNDUP`, `ROUNDDOWN`, `ABS`, `INT`, `SQRT`, `MOD`, `POWER`, `LOG10`, `LEN`, `LOWER`, `UPPER`, `TRIM`, `DATE`, `YEAR`, `MONTH` and `DAY`.
- Syntax errors, unknown names, cycles and excessive work reject an edit. Runtime errors such as `#DIV/0!` appear in cells. The evaluator supports a bounded subset of spreadsheet semantics. It has no cross-sheet links, workbook file import/export, or Excel compatibility guarantee.
- A formula can have up to 128 tokens. Dependency chains stop at 64 formulas. One calculation can visit up to 100,000 range entries. Query text values and intermediate strings have a limit of 4,096 UTF-16 code units each.

## Forms and actions

In a saved chat, try “Create a Dispatch document. Give me an order queue with ID and status, sorted by ID, 25 rows at a time. Watch for changes. Under it put a Route order form to update one order by ID. Offer open, held and closed, initially held.”

The [Dispatch example](../serv/testdata/documents/order-dispatch.json) is a complete create request. Enter an order ID, choose a status and select **Review changes**. Check the table, primary key, column names and values. **Route** submits exactly that change. A policy that requires approval shows the existing approval card with a trial result and the mutation. An applicable autonomy rule or a server configured for direct writes can apply the change at submission. The console refreshes live results after the decision.

### What can run

- Forms target a permitted business table with a single primary key on the default SQL source. A form can insert one row or update a row by that key. Updates require the key and at least one other column. Deletes, bulk changes and arbitrary mutation text are outside this stage.
- Each field names a column, label and type. Use 1–16 fields. Types are `text`, `select`, `integer`, `number`, `checkbox` or `date`. The first five follow the control limits above. Dates use `YYYY-MM-DD`. Numeric `min` and `max` are inclusive. Omitting an `optional` field leaves it out of the mutation. Defaults initialize the form. The server rejects unknown fields and missing required values.
- The service builds a parameterized GraphQL mutation from the saved block on the current revision. The model, formulas, control changes, live refreshes and report captures cannot submit it. Older revisions and frozen reports have no submit button.
- The service checks membership, document policy, writable source, visible fields and the existing mutation permissions. A transaction previews the change and must show exactly one row. Approval checks the current grants, document revision and exact stored mutation and variables again. A superseded proposal cannot run. The preview does not reserve a business row. Another writer can still change that row before the decision.
- The existing private approval store keeps the actor, query, submitted values, preview and outcome. Treat form submissions as retained business data. The document revision contains the form definition and its defaults. Entered values stay out of document content and the author prompt.

### Submitting from a client

POST to the active account's `/api/v1/agent/documents` route. Use the ID and current revision returned when opening the document. The following example requests one change to order 123.

```json
{
  "action": "submit",
  "id": "document-id-from-the-reply",
  "revision": 1,
  "submission": {
    "block": "route",
    "request_id": "dispatch-request-01",
    "values": { "id": 123, "status": "held" }
  }
}
```

Generate a fresh random `request_id` for each deliberate submission. Use 16–80 letters, digits, hyphens or underscores. After a lost response, repeat the identical request with that ID to retrieve its receipt. Changing the payload under a used ID causes a conflict. The stored request claim prevents another execution. A `pending` receipt awaits the owner's decision. An `approved` receipt means execution was claimed and the outcome is still unconfirmed. Check the receipt again or verify the business record before starting another submission. An interruption between the write and receipt update can leave that state unresolved.

## Scrolling and live updates

The Dispatch table uses one ordered GraphQL definition. Set `page_size` to 1–100 on an ordered, ungrouped table. Use a dedicated definition without a limit, offset or cursor. Include a unique key in the ordering for predictable page boundaries. The server adds `first` and `after` and returns the engine's opaque cursor in `cursors[source]`. Scroll near the bottom or choose **Load more rows**. Once the window reaches 1,000 rows, choose **Continue in next window** to replace it with the next page.

A client sends `action: "page"` with the current `id`, `revision`, `period`, `inputs` and `page: { "source": "orders", "cursor": "…" }`. Use the returned `cursor` for the next request. Stop when it is absent. Each page reads current data under the caller's access. A refresh or input change starts again at the first page. **Save report** verifies and freezes the first page only. Later rows and cursors are for browsing.

Set `subscribe: true` on a query-backed view to watch it while the latest revision is open. POST `action: "subscribe"` with the same document reference, dates and inputs and send `Accept: text/event-stream`. The service multiplexes one native GraphQL subscription per watched definition. For a scrolling table it watches the first page. Changes confined to later pages require a refresh. A `change` event carries no rows. The console fetches a fresh authorized snapshot, recalculates sheets and resets paging. Closing the document or changing inputs cancels the previous stream. Use **Reconnect** if updates stop.

## Choosing a document author

Set `agent.document_author` to `axgen` (the default) or `axagent`. The lead exposes the same document tools in both modes. Its own responder produces the chat reply. The document service attaches a reference to the saved revision and React renders the blocks.

| Program | How it produces a patch |
| --- | --- |
| [AxGen](../agent/document_agent.go) | One generator receives the instruction, outline, available fields and block details. It returns a JSON patch. |
| [AxAgent](../agent/document_axagent.go) | The distiller identifies targets and constraints. The executor plans edits and bindings, with a read-only `inspect_block` tool when prefetch left out blocks. The responder writes the JSON patch. Direct response is disabled so all three stages run. |

Both use the configured lead model and the same patch contract. AxAgent runs in completion mode with a four-step actor limit and no code runtime. An inspection can only return an omitted block from the authorized revision, once per block. A selected-block edit never has this tool. Neither author can issue queries or write revisions.

The service applies the proposed patch to an in-memory copy, checks the selected block and rejects replacements of unseen blocks. For new documents it checks explicit requests for verbatim text in a named Markdown note, including the last sentence. An invalid patch gets at most one more draft with feedback and, for untargeted edits, the full permitted context. Each draft has a 96 KiB limit on the document projection including inspections. Both programs go through the same query preview, permission checks and revision commit. The selector is independent of this choice.

## Optional context selection

The author uses the configured lead model. Set `agent.selection.documents` independently of catalog selection and review routing. It defaults to false. The following excerpt uses Jev. Set the named environment variable on the server. This profile also handles [permission lookups](../CONFIG.md#optional-ax-decision-models) unless you add `permissions: false` under `selection`.

```yaml
agent:
  document_author: axgen
  selection:
    documents: true
    provider: typesafe
    model: jev-latest
    api_key_env: TYPESAFE_API_KEY
    startup_budget_ms: 2000
    context_bytes: 98304
```

Selecting a view loads the other views using its definition and its input controls. Selecting a control loads the affected views. For edits without a selected block, the decision model scores compact summaries in batches of up to 16. Consumers of a shared source count as one candidate. The decision model receives the instruction and permitted summaries. When it returns a shortlist, the service adds any blocks named by their full titles in the instruction, then follows the bindings. It matches whole words locally, ignoring case and punctuation. Query text, result rows and full Markdown bodies stay out of that call. The document agent sees the outline, field names and chosen details. It can request full context with an empty patch. Missing scores, refusal, timeout or an empty shortlist use the ordinary authorized context. The selector has no execution or write tools.

The lead has `find_documents`, `open_document`, `create_document` and `edit_document` for eligible private turns. The document author can bind successful reads from the current turn or reuse an existing definition. The service resolves the query text. A title change uses a dedicated `rename` operation, so the model can preserve block contents without copying them. A selected-block tool call can only change that block. Read-only agents, bots and stateless requests get no document tools. A confirmed report routine can invoke a single edit tool bound to its selected notes. The routine handles saving and approval.

## API and access

Use the active account's route for `/api/v1/agent/documents`. GET lists authorized document references and titles. POST accepts one JSON command. The [Southwest sales fixture](../serv/testdata/documents/southwest-sales.json) is a complete create request for a table with `region`, `order_date`, `currency_code` and `net_price`. Its test uses a synthetic region. For Contoso, use an explicit list of stores agreed with the customer.

```json
{
  "action": "edit",
  "id": "document-id-from-the-reply",
  "revision": 1,
  "patch": {
    "rename": { "trend": "Daily net sales" }
  }
}
```

- `create` takes a title and blocks in `patch`, plus named `definitions` as needed. `edit` requires the revision used as the base. An overlapping edit gets HTTP 409. Use `put` to replace full blocks by stable ID or append new ones, `remove` to delete IDs and `order` for a complete permutation. Rebinding a query requires a new definition ID.
- `live` accepts an ID, optional revision, optional `period` with `from` and `to`, and optional `inputs` such as `{"filter_region":"East"}`. Omitted inputs take their saved defaults. `change` accepts the same inputs and requires an exact revision. Send every active override with each request. `capture` requires the reviewed inputs, exact revision and returned `digest`. The server never accepts snapshot rows from a client.
- To join, POST `{"action":"collaborate","id":"…","revision":2}` with `Accept: text/event-stream`. A `presence` event returns `session`, `head` and `cursors`. An `access` event closes the session and requires clearing the view. Editors use their own session for live edits and positions. Send `{"action":"cursor","id":"…","revision":2,"session":"…","cursor":{"block":"note","start":3,"end":7}}`. Use zero-based Unicode code points and an exclusive end. Send equal offsets for a caret, `{"block":"plan","cell":"B2"}` for a spreadsheet or `{"block":""}` to clear. Positions refer to the current committed revision.
- `compare` takes `id`, `revision` and a baseline `capture`. Omit `compare` for current data. For a saved comparison pass `compare: {id, revision, capture}`. To compare across owned documents, also supply `baseline_block` and `block` within `compare` to select the two metrics. The response is the second view with a `changes` array. To ask in chat, attach the baseline location and `capture` plus the same frozen `compare` reference. The service verifies both captures at each turn and when reading protected history.
- `rolling` takes `id`, current `revision`, template `capture` and a `rolling` value of `yesterday`, `last_business_day`, `last_week`, `last_month`, `last_quarter`, `last_year`, `last_fiscal_quarter` or `last_fiscal_year`. The response includes `snapshot.window.baseline`, `previous`, `zone` and `as_of`. Compare the baseline against the returned capture. To freeze a fresh comparison, send `capture` with the baseline capture ID and the fresh digest. Dates and filters come from the baseline.
- For a scheduled report the existing `gj_watch` delivery accepts optional `rolling` and `rule` fields inside `report`. A rule requires `metric` (a block ID) and `operator` (`changed`, `above`, `below`, `increase_pct` or `decrease_pct`). For a threshold comparison supply `threshold` as a decimal string. Optional `decision` names a Markdown block. Optional `investigate` defaults to false. Set `live` only with `investigate: true` and owner consent for current data lookups.
- `revision` takes an ID and revision number and returns the document definition without executing it. `restore` takes an ID, the expected head in `revision` and the older number in `restore_revision`. Both require ownership. Restore checks update access and returns HTTP 409 on a concurrent edit.
- `maintenance` requires the current `id` and `revision` plus a `maintenance` object such as `{"purpose":"Weekly orders","refresh":"scheduled","edits":"review","checkpoints":"on_change","protected":["decision"]}`. Use actual block IDs. The purpose is limited to 512 bytes. Owner history includes `maintenance` when configured and `can_review_edits`. A manual `capture` accepts a `label` of up to 160 bytes.
- `proposal` takes an owner’s `id`, `revision` and `approval_id` for a pending edit. It returns `before`, `after`, `checkpoint` and the approval `hash`. Use the existing approval decision endpoint with this hash. Checkpoint metadata is available on `origin.checkpoint` for revisions and `snapshot.checkpoint` for captures.
- `timeline` takes the document ID and returns up to five revision labels and five report labels after checking access to the underlying content. For older revisions pass `before_revision` as the numeric part of `next_revision`. For older reports pass `before_capture` with `next_capture`. The lead uses `document_history` to page through points, `compare_document` to inspect a pair and `checkpoint_document` for a named save.
- `history` returns the head, up to 100 capture references in descending order and the IDs of date-bound metrics in `dated_metrics`. Use `has_older` and `has_newer` to navigate. Pass the oldest visible ID as `before_capture` or the newest as `after_capture`. Each ID must belong to this document. `frozen` takes the ID, revision and `capture`. The server rechecks each parent revision before returning its contents.
- `status` takes an ID and optional revision. It returns the authorized head number and access information without reading live business rows. `access` returns the owner's current audience and `version`. For a first grant, send `{"action":"share","id":"…","revision":2,"sharing":{"version":"","recipient":"42","mode":"editor"}}`. For a replacement use the latest returned version. Modes are `viewer`, `editor` and `report`. A report requires the matching top-level `capture` and revision. To revoke, send `{"action":"revoke","id":"…","sharing":{"version":"…","grant":"…"}}`. Reload the audience after HTTP 409.
- For live sharing, use `preview_share` with the same payload as `share` to get `preview.sections` and `preview.shared_title` without changing access. To limit either request to selected block IDs, include `"sections":["dispatch","count"]` and optionally `"shared_title":"Dispatch"` inside `sharing`. Omit both for automatic access. An empty selection is invalid. Include required controls. The preview lists only currently eligible IDs.
- A filtered view returns `access.limited` and an opaque `access.visibility`. Discard cached content and local drafts if the grant or visibility changes. An edit applies to the visible sections alone. Omitted sections stay in the same saved revision. An owner who receives `access.private_only` can revoke existing grants but cannot share that revision.
- The account directory, versioned installation, saved threads and the `gj_document` owner policy are required. This policy governs REST and agent operations. There is no public GraphQL document table. A chat link grants no access. Shares bind a membership in that account and the installation configuration version. A configuration change can require the owner to grant access again. Removing and re-enrolling a member does not transfer ownership or restore shares. Pending form approvals require the original editor grant to remain valid.
- Data blocks require a fixed workspace role and verifiable historical access to a base table on the primary SQL source. Supported backends for the access proof are SQLite, PostgreSQL, MySQL and MariaDB. Per-user row predicates, views, remote or managed reads, cross-source joins, writes and unverified dependencies are rejected. The access check also pins the source, role, label, namespace and schema. Changes to those boundaries can make existing revisions unavailable.
- The first version supports up to 32 blocks, eight named reads and 64 KiB per revision. A definition has a single flat root, up to 32 fields and at most 8 KiB of GraphQL. Use explicit ordering for lists and grouped results. The effective limit is at most 500 rows per definition. The console labels results that reach the limit. Use a separate database aggregate for a metric. The raw result budget is 1 MiB per refresh. Business reads share a 15-second timeout.
- Revisions store block text, definitions, provenance and authorization evidence. Captures also retain the reviewed data. The installation stores these until removed through installation maintenance. This version has no retention scheduler or export. Only use sources permitted for this retention.

## Verification

The [live permission test](../serv/document_chat_test.go) asks the same question about the same revision in two private chats. It checks both the context given to the agent and the final answers. The owner and viewer should get the order count. Only the owner should get the restricted status. The [service tests](../serv/document_sections_test.go) cover these boundaries without a provider, including approvals, restoration and permissions changing during collaboration.

```sh
go test ./agent ./serv -run '^Test(Document|ScheduledDocument)' -count=1
go test ./serv -run '^TestDocumentSouthwestSales$' -v
(cd serv/web && npm test -- src/pages/DocumentSheet.test.jsx src/pages/Spreadsheet.test.jsx src/pages/DocumentActions.test.jsx src/pages/DocumentSharing.test.jsx src/pages/DocumentLive.test.jsx)
GJ_DOCUMENT_REPEATS=3 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=forms GJ_DOCUMENT_REPEATS=3 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=collaboration GJ_DOCUMENT_REPEATS=3 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=realtime GJ_DOCUMENT_REPEATS=3 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=conversation GJ_DOCUMENT_REPEATS=3 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=investigation GJ_DOCUMENT_REPEATS=2 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=rolling GJ_DOCUMENT_REPEATS=2 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=maintenance GJ_DOCUMENT_REPEATS=2 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=workspace GJ_DOCUMENT_REPEATS=2 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=batch GJ_DOCUMENT_REPEATS=2 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
GJ_DOCUMENT_GROUP=replay GJ_DOCUMENT_REPEATS=2 GJ_DOCUMENT_WORKERS=4 scripts/agent-document-eval.sh
```

The Southwest demonstration requires no provider keys. The fixture starts with $499 in May sales. After a $125 sale arrives, refresh returns $624, May 31 alone returns $125 and the frozen report still shows $499. All reads stay on revision 1.

The same test then opens the interactive regional document. Switching from Southwest to East changes sales from $624 to $1,000. The chart and table share one daily result, and the all-region total of $1,624 comes from the cache. Narrowing the date range to May 31 runs all three queries again. East has no matching sales that day, and the all-region total is $125.

The [comparison script](../scripts/agent-document-eval.sh) reads `OPENAI_API_KEY` from the environment or root `.env`. It compares both authors without a separate decision model by default. To add the two configurations with selection, [configure the Ax profile](../CONFIG.md#optional-ax-decision-models) and set `GJ_AGENT_SELECTION_DOCUMENTS=true`. Set `GJ_DOCUMENT_GROUP=controls` to measure the new interactive cases alone. Use `GJ_DOCUMENT_GROUP=sheets` for spreadsheets or `GJ_DOCUMENT_GROUP=forms` for forms and actions. Use `collaboration` for independent blocks or `realtime` for simultaneous changes inside notes and sheets. Use `conversation` for selected locations and related edits. Other groups are `basic`, `create` and `edit`. The independent chat tests run in all modes. Override `GJ_DOCUMENT_MODEL` or `GJ_AGENT_SELECTION_MODEL` to change models. Each trial records whether selection was enabled under `selection`. By default the script runs one repeat with three workers. Each worker runs the selected configurations serially for one case. The order rotates across cases and repeats. Set `GJ_DOCUMENT_WORKERS=1` to avoid concurrent provider calls.

The [first 24 synthetic tasks](../agent/document_corpus_test.go) cover six basic requests, four more complex creations, six more complex edits and eight interactive requests. The interactive cases include one input shared across several views, multiple input types, a filtered metric beside an unfiltered total, and adding, editing or removing bindings while preserving the rest of a document. They include an eight-block board report with opaque source IDs, two different data sources with identical fields, inserting metrics while reordering existing blocks, and changing three sections of a 22-block document. The [runner](../agent/document_live_test.go) checks the entire resulting revision, including untouched text, block IDs, order, fields and query bindings. It accepts arbitrary IDs and unspecified titles on new blocks. A correct output with a failed selector or missing stage still fails the test.

The [12 spreadsheet tasks](../agent/document_sheet_corpus_test.go) add four creations and eight edits. The grader keeps existing formulas, untouched content, range bindings and formats exact. It permits different formulas for newly requested calculations when all outputs match the reference across changes to source rows, numeric inputs, booleans and region choices. Empty reads and zero inputs check whether requested fallback formulas actually work. Calculation checks run after the author timer stops.

The [12 forms tasks](../agent/document_form_corpus_test.go) bring the comparison to 48 tasks. Four creations and eight edits cover inserts, keyed updates, dates and numeric bounds, optional fields, default changes, multiple forms, rebinding, retiring an action and changing page size and subscription settings. The grader checks the resulting structure and preservation of other blocks. Separate service tests exercise real mutations, rejection, changed grants, stale decisions, duplicate delivery, cursor paging and native subscriptions.

The [12 collaboration tasks](../agent/document_collaboration_test.go) bring the corpus to 60. Four creations combine shift notes, forms, charts, query bindings and live scrolling queues. Eight edits change multiple blocks, retire actions, reorder sections or adjust subscriptions and validation rules. Each edit must preserve an independent peer edit and reject an overlapping one. The [sharing tests](../serv/document_share_test.go) cover authorization, frozen reports, concurrent commits, re-enrollment, stale grants, revocation during streaming and approval checks.

The [12 real-time tasks](../agent/document_realtime_test.go) bring the corpus to 72. Four creations combine multi-sentence notes, a capacity formula, live order queues, charts and action forms. Eight edits race a peer who appends a sentence and changes a different input on the same sheet. The grader compares the full saved representation after merging and requires conflicts on overlapping changes. An empty optional format or range map is equivalent to an omitted one. Any added format or binding still counts as a change. [Service tests](../serv/document_presence_test.go) check the authenticated cursor stream, the recomputed formula, session isolation and revocation. [Console tests](../serv/web/src/pages/DocumentLive.test.jsx) cover local selections, queued typing, reconnects, filters, conflicts and cell autosaves.

The [16 conversation tasks](../agent/document_selection_test.go) bring the corpus to 88. Three creations combine multi-line notes, calculated sheets, charts, scrolling queues and forms. Eight targeted edits cover three text ranges, three cells and two blocks. Identical phrases and matching cell addresses on different sheets make the selection essential. Five broader edits change multiple blocks, including nearly identical sheets and notes. The grader checks the whole revision for unintended changes.

The [concurrent save test](../serv/document_share_test.go) ran 325 times with the managed SQLite settings and 325 times with two connections that had loaded the schema, rollback journaling and no busy timeout. All 650 passed. Both configurations check that simultaneous independent saves survive, overlapping edits conflict and revocation prevents a prepared edit from committing.

The script saves per-trial results under `.graphjin-evals/documents/` or `GJ_DOCUMENT_REPORT`. Each trial includes the configuration, order, elapsed time, selector usage, stage calls, inspection count, loaded IDs and error if any. `author_calls` counts drafts, including a retry. Subtract `selection` from `usage` to isolate author model calls and tokens. `context_bytes` counts the document projection and any extra lookups for each draft. The provider token counts include repeated inputs and the stage prompts.

A [separate chat test](../serv/document_live_test.go) runs both authors with the real lead and data agent in disposable accounts. It checks that a direct question creates nothing, that the saved report shows one closed and two open orders, and that renaming a selected chart preserves everything else. It also asks for a separate document with an interactive dropdown and checks the stored metric changes from two open orders to one closed order. The chat test then appends a forecast to the saved chart and table, changes one assumption and checks the new projection and all preserved views. The four-way comparison measures drafting in isolation and excludes data discovery, database reads, persistence and UI rendering.

See the [design proposal](proposals/universal-document.md) for the later phases.

### Historical maintenance replay on December 29, 2026

The [authoring cases](../agent/document_replay_test.go) cover three creations and nine edits, including a strict threshold, a one-cent correction, a negative baseline, a zero baseline, revised formulas and protected decisions. The grader checks the entire document and evaluates formulas against changed inputs. Each configuration ran each case twice with `gpt-6-luna`. All 96 first drafts passed. Only the 18 edits in each configuration were eligible for `jev-latest`.

| Author | Jev | Correct | Median | 95th percentile | Author tokens | Selector tokens |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| AxGen | Off | 24/24 | 2.71 s | 4.58 s | 72,094 | 0 |
| AxGen | On | 24/24 | 2.93 s | 4.00 s | 53,321 | 92,742 |
| AxAgent | Off | 24/24 | 6.94 s | 11.33 s | 228,883 | 0 |
| AxAgent | On | 24/24 | 7.38 s | 11.57 s | 177,570 | 92,742 |

On eligible edits, author tokens fell from 61,190 to 42,570 with AxGen and from 192,878 to 140,879 with AxAgent. Median selection took 180 ms and 204 ms respectively. Selector tokens are separate. Total cost depends on model pricing. These are synthetic authoring times. The initial replay itself uses neither model.

The [service tests](../serv/document_replay_test.go) saved a baseline, a quiet report, a match and a repeated match, then cleared the live source. They checked a draft for two notes, three edited inputs and two dependent formulas across two sheets. All eight live draft trials passed after the assertion was corrected to include the reporting period appended by the service. Eight live scheduled batch runs also passed. In a separate workspace check the lead asked for clarification about an untitled metric and one scheduled draft failed. History now identifies untitled metrics by the saved result and field. All eight workspace trials passed on rerun. A failed scheduled draft still leaves the saved report intact and creates no partial edit.

### Multiple notes and cells on December 29, 2026

The [batch cases](../agent/document_batch_test.go) cover three report creations and nine edits, repeated twice with `gpt-6-luna`. They include two sheets, multiple notes, protected decisions, a negative baseline, a zero baseline and a one-cent correction. The grader checks the entire revision and recalculates sheets under changed inputs. Only the 18 edits in each arm were eligible for optional `jev-latest` selection.

| Author | Jev enabled | Correct | First draft accepted | Median | 95th percentile | Author tokens | Selector tokens |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | No | 24/24 | 24 | 2.56 s | 3.67 s | 70,036 | 0 |
| AxGen | Yes | 24/24 | 23 | 2.61 s | 4.09 s | 55,640 | 89,516 |
| AxAgent | No | 24/24 | 24 | 6.66 s | 8.10 s | 220,832 | 0 |
| AxAgent | Yes | 24/24 | 24 | 6.91 s | 8.72 s | 168,171 | 89,516 |

Across eligible edits, Jev reduced author tokens from 59,360 to 45,069 for AxGen and from 186,912 to 134,493 for AxAgent. Median selector time was 193 ms and 197 ms respectively. AxGen stays the default. Selection is optional. Token savings on the author alone do not establish total cost savings.

The first two runs each passed 94/96. All misses involved creation. One draft substituted a sheet for a metric. More specific examples helped distinguish the two. A diagnostic rerun revealed a missing closing quote in an `IF` text argument. For both authors, a generated formula can now recover that final quote when the exact literal appears in the request. The ordinary formula checks still run. The table shows the subsequent full rerun. Results measure consistency on these synthetic tasks.

The [scheduled tests](../serv/document_batch_test.go) separately check the actual routine, lead, document author, proposal and approved revision. Each mixed run selects two notes and three cells across two sheets. The final live check passed all 16 runs across the four configurations, with two repeats each for the mixed batch and the older single-note schedule. Deterministic tests also cover automatic saves, cell-only runs, retries after an incomplete draft, repeated unchanged results and stale approvals.

### Workspace comparison on December 29, 2026

The [workspace cases](../agent/document_workspace_test.go) cover four creations, six broad edits and two selected note replacements. They combine regional controls, audit formulas, restatements, protected decisions and historical findings. The four configurations used the same 12 synthetic tasks twice with `gpt-6-luna`. Only the six broad edits per repeat are eligible for `jev-latest`.

| Author | Jev enabled | Correct | First attempt | Median | 95th percentile | Author tokens | Selector tokens |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | No | 24/24 | 23 | 2.42 s | 4.56 s | 55,370 | 0 |
| AxGen | Yes | 24/24 | 23 | 2.87 s | 4.78 s | 47,000 | 57,228 |
| AxAgent | No | 24/24 | 23 | 7.21 s | 11.52 s | 171,578 | 0 |
| AxAgent | Yes | 24/24 | 23 | 7.57 s | 14.63 s | 143,766 | 57,228 |

The first run passed 94 of 96 trials. Both misses involved creating a unit cost audit with AxAgent. A follow-up isolated a malformed nested spreadsheet block and a grouped source selected for a standalone total. After clarifying the spreadsheet example and source metadata, 95 of 96 passed. One note lost its requested title. The author now checks both common ways of specifying a quoted title and exact body. The table shows the full rerun following those changes. All four configurations needed one repair. Selection reduced author tokens, added latency and used a separate model. The median selection times were 189 ms with AxGen and 205 ms with AxAgent. AxGen stays the default and selection remains optional.

The [end-to-end evaluation](../serv/document_live_test.go) separately exercises the lead, a named checkpoint, a historical comparison after the source changes, a scheduled edit and owner approval. Early runs sometimes stopped at checkpoint labels or failed to draft the note. The lead now receives the selected note and up to eight verified metric changes for the newest compatible pair on a history page. These changes come from the two reports already loaded. Older pairs can be compared with `compare_document`. All eight runs passed in the final two repeats across the four configurations. The [routine tests](../serv/document_workspace_test.go) cover consecutive updates, stale proposals, unchanged runs, sharing restrictions and manual edits.

### Maintenance comparison on December 28, 2026

The [12 maintenance cases](../agent/document_maintenance_test.go) bring the corpus to 120 tasks. Four creations and eight edits combine signed decisions, similar notes, dated metrics, regional controls, threshold formulas and changes across spreadsheets. The grader checks protected content, unaffected blocks, bindings and formula behavior under changed inputs. Two repeats with four workers used `gpt-6-luna` and optional `jev-latest`. Tokens are totals across 24 trials per row.

| Author | Creations | Edits | First attempt | Median | P95 | Author tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 8/8 | 16/16 | 23/24 | 2.79 s | 6.35 s | 61,252 | 0 |
| AxGen with Jev | 8/8 | 16/16 | 24/24 | 3.31 s | 4.37 s | 43,640 | 76,068 |
| AxAgent | 7/8 | 16/16 | 19/24 | 8.02 s | 23.21 s | 203,508 | 0 |
| AxAgent with Jev | 8/8 | 16/16 | 18/24 | 10.34 s | 20.28 s | 165,166 | 76,068 |

The strict run passed 95 of 96 trials. AxAgent exhausted its attempts on one variance report creation. Creation skips prefetch in both configurations. On the 16 eligible edits, Jev reduced AxGen author tokens from 48,469 to 32,946 and AxAgent author tokens from 147,456 to 104,655. Median selection took 231 ms and 327 ms respectively. Total token counts rose when including Jev. AxGen remains the default. Prefetch is optional.

The [live thread test](../serv/document_live_test.go) separately checked all four configurations on a targeted edit, from the lead through review to the saved revision. A selected block bypasses prefetch. [Service tests](../serv/document_maintenance_test.go) check protected and stale drafts, approval rollback, concurrent decisions, re-enrollment and corrections to either reporting period. [Schedule tests](../serv/document_routine_test.go) cover policy changes and quiet receipts for unchanged reports.

### Rolling report comparison on December 28, 2026

The [12 rolling report cases](../agent/document_rolling_test.go) add four creations and eight edits to the corpus. They cover dated metrics, regional filters, decisions, negative inputs, percentage thresholds and multi-sheet edits. The service supplies dates. The author writes the patch. The grader checks the whole revision and tests new formulas against changed inputs. Two repeats with four workers used `gpt-6-luna` and optional `jev-latest`.

| Author | Strict | First attempt | Median | P95 | Author tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 24/24 | 23/24 | 2.64 s | 4.13 s | 56,612 | 0 |
| AxGen with Jev | 24/24 | 24/24 | 2.92 s | 4.21 s | 46,719 | 65,212 |
| AxAgent | 24/24 | 22/24 | 6.48 s | 25.98 s | 183,320 | 0 |
| AxAgent with Jev | 24/24 | 23/24 | 7.71 s | 10.77 s | 153,529 | 65,212 |

The table shows the final run. Two earlier runs each scored 95/96. AxAgent combined standalone metrics with the sensitivity sheet. Its instructions now distinguish the requested metric blocks from a separate spreadsheet. Creation skips prefetch in every arm.

All four arms passed all 16 eligible edits. On these edits Jev reduced AxGen author tokens from 44,589 to 35,941 and AxAgent author tokens from 136,300 to 113,334. Median selection times were 209 ms and 253 ms respectively. AxGen stays the default. Jev remains optional.

[Service checks](../serv/document_rolling_test.go) verify the calendar, thresholds, evidence replay, restored revisions and atomic writes. The live lead identified a drop from four orders to three as 25%. [Scheduled delivery tests](../serv/document_routine_test.go) exercise two successive weeks, private and shared results, a delayed tick and recovery on a single database connection. The second week added one snapshot, kept the same document and revision and made zero model calls.

[History tests](../serv/document_refresh_test.go) traverse 10,001 points, including ties across pages. Run `go test ./serv -run '^$' -bench '^BenchmarkDocumentHistory$' -benchtime=100x -count=5` to compare deep page reads and weekly refreshes with 1,000 and 100,000 prior entries. The benchmark uses SQLite with synthetic history metadata, a small orders fixture and two dated queries. It excludes model latency, session startup, scheduler dispatch and network delivery. The table shows the median of five runs of 100 operations on an Apple M1 Pro.

| Prior entries | Read 100 old references | Refresh two weeks | Allocated per refresh |
| ---: | ---: | ---: | ---: |
| 1,000 | 0.70 ms | 4.23 ms | 1.07 MB |
| 100,000 | 0.72 ms | 3.98 ms | 1.08 MB |

The number of history entries read per refresh is bounded. The latency ranges overlapped. Storage grows with the saved results, and source query cost depends on the underlying data and indexes. The [live refresh check](../serv/document_live_test.go) exercises two consecutive weeks on an existing report and on a new report created in chat. Both paths check the actual counts, unchanged document ID and revision, reuse of the prior baseline and absence of data delegation during refresh.

### Report investigation comparison on December 28, 2026

Eight [authoring tasks](../agent/document_investigation_test.go) add three creations and five multi-block edits. They cover preserving a qualified finding, distinguishing sales from refunds, tracking a decision and its outcome, and keeping other notes and query bindings intact. Two repeats with four workers used `gpt-6-luna` and optional `jev-latest`. All 64 trials passed on the first attempt. Times cover authoring only.

| Author | Strict | Median | P95 | Author tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: |
| AxGen | 16/16 | 2.12 s | 3.40 s | 26,838 | 0 |
| AxGen with Jev | 16/16 | 2.23 s | 3.87 s | 18,869 | 31,496 |
| AxAgent | 16/16 | 6.71 s | 8.42 s | 77,444 | 0 |
| AxAgent with Jev | 16/16 | 7.38 s | 9.26 s | 55,058 | 31,496 |

On the ten eligible edits per configuration, Jev reduced author tokens from 20,634 to 12,529 for AxGen and from 59,889 to 37,359 for AxAgent. Median selection times were 141 ms and 377 ms respectively. AxGen remains the default and Jev remains optional. The [lead investigation](../serv/document_compare_test.go) separately checks the frozen counts and limits on causal attribution. It does not invoke either document author. [Schedule tests](../serv/document_routine_test.go) exercise delivery, private findings, quiet checks, retries, access loss and re-enrollment.

### Document conversation comparison on December 28, 2026

The run used `gpt-6-luna` and optional `jev-latest` with four workers and three repeats of the 16 conversation tasks. Each configuration went first 12 times. Times cover authoring, including selection and retries. They exclude the lead, database and rendering.

| Author | Created | Edited | First try | Strict | Median | P95 | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 9/9 | 39/39 | 48/48 | 48/48 | 2.32 s | 8.15 s | 111,925 | 0 |
| AxGen with Jev | 9/9 | 39/39 | 47/48 | 48/48 | 2.48 s | 7.69 s | 98,499 | 61,284 |
| AxAgent | 9/9 | 39/39 | 48/48 | 48/48 | 5.77 s | 12.58 s | 346,913 | 0 |
| AxAgent with Jev | 9/9 | 39/39 | 47/48 | 48/48 | 6.73 s | 13.86 s | 305,278 | 61,284 |

All 192 trials passed, including 96 targeted edits. Creations and explicit selections skip Jev. On the 15 broader edits per configuration, Jev reduced Luna tokens from 48,313 to 34,456 for AxGen (29%) and from 149,395 to 101,152 for AxAgent (32%). Median selection time was 268 ms and 382 ms respectively. AxGen with Jev retried `chat-forms-and-chart`. AxAgent with Jev enabled retried `chat-cell-input`, which bypassed selection. AxGen remains the default.

The first comparison also passed 192/192 author trials, but all four [five-turn chats](../serv/document_chat_test.go) failed. Three confused editing a local formula with a business data write and one retained the original phrase in a replacement. We clarified the lead's permissions and made the service splice replacement text at the selected offsets. The revised chat passed with each author and Jev both enabled and disabled. Each run explains 8 × 6 = 48, considers doubling the second input without saving, discusses the full note, replaces only the last occurrence of a phrase, then edits and formats one formula. The test checks both changes in revision 3. These targeted chats bypass Jev even when enabled.

A subsequent live check caught a duplicate tool call. The formula was saved, but the lead interpreted the rejected retry as a failed edit. [The lead](../agent/lead_document.go) now returns the original receipt for an identical repeat in that turn. A different second edit cannot write another revision. A [regression test](../agent/document_eval_test.go) checks the number of writes and the final reply.

### Real-time editing comparison on December 28, 2026

The final run used `gpt-6-luna` and optional `jev-latest` with four workers and three repeats of the 12 real-time cases. Each configuration went first nine times. The times below measure authoring, including selection and retries. They exclude cursor delivery, database work and rendering.

| Author | Created | Edited | First try | Strict | Median | P95 | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 12/12 | 24/24 | 36/36 | 36/36 | 2.28 s | 4.09 s | 89,778 | 0 |
| AxGen with Jev | 12/12 | 24/24 | 36/36 | 36/36 | 2.62 s | 3.77 s | 70,278 | 70,644 |
| AxAgent | 12/12 | 24/24 | 36/36 | 36/36 | 6.98 s | 11.27 s | 277,395 | 0 |
| AxAgent with Jev | 11/12 | 24/24 | 34/36 | 35/36 | 8.07 s | 19.97 s | 229,765 | 70,644 |

All 96 concurrent edits passed on the first draft. Of the 48 creations, one AxAgent attempt on `live-checks` still failed validation after repair. That trial had Jev enabled, but creation skips prefetch. The live comparison therefore failed its all-correct gate at 143/144. All eight separate lead-agent chat scenarios passed across both authors and both settings, including a peer editing the same paragraph.

On the 21 eligible edits per configuration, Jev reduced Luna tokens from 65,067 to 45,443 for AxGen (30%) and from 200,268 to 143,358 for AxAgent (28%). Median selection time was 111 ms for each. Three AxGen and two AxAgent selections returned no matches and used the full authorized context. Median drafting time increased in both configurations. Token counts for the two models have different prices. AxGen remains the default and selection is optional.

The first two development runs passed 286/288. Both misses omitted the last sentence of a requested note. With the verbatim check in place the next two runs passed 286/288, with one invalid chart edit and one invalid creation after repair. AxGen with Jev needed a second draft on 27 of 42 eligible edits. Adding explicit title matches reduced this to zero across the last two runs. The penultimate run scored 143/144 because the grader flagged a spreadsheet with identical saved JSON. We corrected the grader and ran the full comparison again for the table above.

### Sharing and collaboration comparison on December 28, 2026

Two matched runs used `gpt-6-luna` and optional `jev-latest` on the 12 new cases. Each run used three repeats and four workers. Each configuration went first 18 times across both runs. First try counts a correct patch without author repair. The strict check also requires the configured selector to succeed on eligible edits.

| Author | Created | Edited | First try | Strict | Median | P95 | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 24/24 | 48/48 | 72/72 | 72/72 | 2.46 s | 3.74 s | 149,256 | 0 |
| AxGen with Jev | 24/24 | 48/48 | 72/72 | 72/72 | 2.93 s | 3.96 s | 116,027 | 133,980 |
| AxAgent | 24/24 | 48/48 | 71/72 | 72/72 | 7.07 s | 11.23 s | 458,851 | 0 |
| AxAgent with Jev | 24/24 | 48/48 | 72/72 | 71/72 | 8.15 s | 11.58 s | 361,041 | 130,798 |

All 288 final drafts were correct. One of 84 selector calls timed out in the first run. AxAgent used the ordinary authorized context and returned the correct patch. That run passed 143 of 144 strict checks. The second passed all 144. AxAgent without Jev needed one author repair.

The four creations and one explicitly selected edit skip the selector. On the remaining 42 edits per configuration, Jev reduced Luna tokens from 108,753 to 75,623 for AxGen (30%) and from 328,882 to 234,913 for AxAgent (29%). Median selection took 216 ms and 222 ms respectively. AxGen remains the default. Jev is optional. These token totals measure usage, and costs depend on the two models' prices and caching.

All four configurations also passed the two-member chat test. The owner created a shift briefing, explicitly shared it with an editor and changed the safety note. The editor started from the first revision in a separate private chat. The resulting third revision preserved both people's changes. Revoking access blocked the next read.

### Phase 2, stage 3 forms and actions comparison on December 28, 2026

The run used `gpt-6-luna` and optional `jev-latest` with four workers and three repeats of the 12 forms tasks. Each configuration ran first nine times. Four creations and one selected edit per repeat skip selection. The other seven edits can use it. First try counts drafts accepted without repair.

| Author | Created | Edited | First try | Median | P95 | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 12/12 | 24/24 | 36/36 | 2.41 s | 3.87 s | 74,046 | 0 |
| AxGen with Jev | 12/12 | 24/24 | 34/36 | 2.55 s | 5.09 s | 62,724 | 59,430 |
| AxAgent | 12/12 | 24/24 | 36/36 | 7.28 s | 11.36 s | 226,802 | 0 |
| AxAgent with Jev | 12/12 | 24/24 | 33/36 | 7.58 s | 17.27 s | 198,217 | 59,430 |

**All 144 forms trials passed.** AxGen remains the default. It used 36 Luna calls without Jev and 38 with Jev. AxAgent used 108 and 119 calls respectively. Two of the three AxAgent repairs with Jev configured happened on creations that skipped selection.

Across the 21 eligible edits in each configuration, Jev reduced Luna tokens from 53,286 to 42,238 for AxGen (21%) and from 160,956 to 124,790 for AxAgent (22%). Median selection took 102 ms and 113 ms respectively. Including field labels with the table and operation in the selector summaries reduced empty shortlists from 20 out of 42 in the previous run to six in this run. An empty shortlist uses the full permitted context. The selector gets no submitted values. Prices and cache discounts determine the net cost.

The initial pilot passed 42 of 48 trials. The six misses involved ambiguous form titles and field labels. The final prompts name those strings explicitly and the grader still requires exact matches. A separate lead test initially opened a document without applying the requested edit. The console's explicit edit instruction now pins the tool, document and revision. Both authors passed the separate creation, edit, preview and approval flow with prefetch on and off. The test checks that authoring leaves the first order intact and that approval changes only the chosen order.

An additional live case combines a watched order table and a form. Early runs lost a requested note or tried to start a subscription in the data worker. The lead now preserves the original request for explicit document creation. For those requests and console edits it uses a read-only worker. For a scrolling table, the worker fetches ordered rows and the document service applies the page size. Both authors passed this extended flow with selection on and off. Each test opened the first row, followed the returned cursor to the second and checked both statuses before submitting the separate form. A service test verifies that a database change delivers an invalidation without any row data.

### Phase 2, stage 2 spreadsheet comparison on December 28, 2026

The spreadsheet cases include a sales plan sharing a chart's source, regional unit economics, a sensitivity table and a local launch budget. Edits change assumptions and conditional formulas, clear a formatted row, rebind a source, add a shared filter and update two sheets in a single revision.

The run used `gpt-6-luna`, optional `jev-latest`, four workers and three repeats of the 12 tasks. The four creations and the explicitly selected edit skip prefetch. Seven untargeted edits per repeat can use it. Author and selector tokens are reported separately. Each configuration went first nine times.

| Author | Created | Edited | First try | Median | P95 | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 12/12 | 24/24 | 36/36 | 3.04 s | 5.62 s | 82,276 | 0 |
| AxGen with Jev | 12/12 | 24/24 | 36/36 | 2.94 s | 4.60 s | 65,357 | 55,536 |
| AxAgent | 12/12 | 24/24 | 35/36 | 7.58 s | 11.86 s | 250,850 | 0 |
| AxAgent with Jev | 12/12 | 24/24 | 33/36 | 8.11 s | 20.28 s | 216,139 | 55,536 |

**All 144 spreadsheet trials passed.** AxGen remains the default. Each AxGen configuration used 36 Luna calls. AxAgent used 111 calls without Jev and 118 with it. Every AxAgent trial ran the distiller, executor and responder. Two of the three repairs with Jev enabled were on requests that skipped prefetch.

On the 21 eligible edits per configuration, Jev reduced Luna tokens from 59,975 to 43,340 for AxGen (28%) and from 184,899 to 140,677 for AxAgent (24%). Median selector time was 155 ms and 158 ms respectively. Six AxGen and five AxAgent shortlists were empty, so the author received the full authorized context. All 42 prefetch calls completed. Total cost depends on each provider's pricing and cache discounts.

In separate live chat tests, both authors passed with prefetch on and off. An earlier attempt stopped after opening the outline. The lead now gets explicit instructions to edit when the user gives the document ID, revision and requested change. The tests verify that three orders project to four at 25% growth and to five at 50%, with the original chart and table intact.

**Earlier runs.** A pilot exposed a problem with longer documents. AxAgent automatically shortened the projection, leaving the responder without the full cells. The author now keeps the service-bounded projection intact. In the subsequent 36-task comparison, 429 of 432 trials passed. All three failures involved spreadsheets. AxAgent returned incomplete JSON twice and AxGen counted matching rows instead of summing the order counts once.

The next run used an array of edits with one entry per spreadsheet. It passed 142 of 144 spreadsheet trials. AxGen with Jev enabled changed the wrong assumption once and calculated the increase alone instead of the final amount once. That second failure was on a creation, where the selector never ran. Both authors now receive guidance on relative changes and grouped counts. The latest run uses the stricter calculation checks described above. These runs measure consistency on a small synthetic corpus.

### Phase 2, stage 1 comparison on December 28, 2026

AxGen remains the default. Both programs passed **all 96 interactive trials**. AxGen used fewer Luna tokens and had the lowest median latency on this sample.

The comparison used `gpt-6-luna`, optional `jev-latest`, four workers and three repeats of each of 24 tasks. Each configuration ran first 18 times. The table isolates the eight new interactive tasks, with 24 trials per configuration. Token counts sum all drafts including repairs.

| Author | Correct | First try | Median | P95 | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 24/24 | 24/24 | 2.16 s | 3.32 s | 35,564 | 0 |
| AxGen with Jev | 24/24 | 22/24 | 2.35 s | 4.62 s | 31,502 | 28,332 |
| AxAgent | 24/24 | 24/24 | 7.13 s | 10.13 s | 102,923 | 0 |
| AxAgent with Jev | 24/24 | 21/24 | 7.78 s | 15.25 s | 98,379 | 28,332 |

Four interactive tasks per repeat were eligible for selection. The three creations and the explicitly selected dropdown edit bypassed it. Across the 12 eligible trials per configuration, Jev reduced Luna tokens from 23,335 to 19,284 for AxGen (17%) and from 68,563 to 64,281 for AxAgent (6%). Median selector times were 125 ms and 121 ms respectively. All five interactive retries occurred when removing a filter and reconnecting three views. Measure the effect of those extra drafts alongside the price of the decision model.

| Full corpus | Correct | First try | Median | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: |
| AxGen | 72/72 | 72/72 | 2.07 s | 108,023 | 0 |
| AxGen with Jev | 72/72 | 67/72 | 2.16 s | 92,016 | 98,163 |
| AxAgent | 71/72 | 71/72 | 6.59 s | 310,693 | 0 |
| AxAgent with Jev | 72/72 | 67/72 | 6.93 s | 269,220 | 98,163 |

The full run had one failure. AxAgent without Jev bound a total to daily sales in the insert-and-reorder case. The service rejects grouped metrics during preview. Both authors now receive feedback about mixed aggregate and dimension fields while they can still repair a draft. A separate rerun of the six complex editing tasks passed 72/72 across three repeats and four configurations. The table retains the original result.

Both authors also passed the live chat checks. When the lead saves a new document or edits a selected control, the receipt includes the control settings and the IDs of affected views so the lead can confirm what was saved. It omits query text, data rows and Markdown bodies.

In an earlier run before introducing short source references and explicit control descriptors, the interactive trials scored 83/96. The authors sometimes copied an opaque ID incorrectly or omitted the `filter_` prefix. The same grader checks the complete saved bindings in both runs. Repeats use the same synthetic tasks. They measure consistency on these examples and cannot establish general production accuracy.

### Phase 1 comparison on December 28, 2026

We ran `gpt-6-luna` with and without `jev-latest`. Each configuration saw all 16 tasks three times. Four workers ran matched sets. Each configuration went first 12 times. Token counts are totals over 48 drafts including any retries. First try means a correct first patch and permits extra executor tool calls.

| Author | Correct | First try | Median | P95 | Author calls to Luna | Luna tokens | Jev tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| AxGen | 48/48 | 48/48 | 1.72 s | 4.09 s | 48 | 66,735 | 0 |
| AxGen with Jev | 48/48 | 45/48 | 1.84 s | 4.57 s | 51 | 53,478 | 69,831 |
| AxAgent | 48/48 | 48/48 | 5.38 s | 9.00 s | 144 | 202,418 | 0 |
| AxAgent with Jev | 48/48 | 48/48 | 5.86 s | 9.46 s | 147 | 150,601 | 69,831 |

**Where Jev ran.** Ten of the 16 tasks per repeat were untargeted edits. The five creation requests and one selected-block request bypassed Jev. Across the 60 eligible trials with Jev enabled, selection took a median of 91 ms per edit, including both batches on the longest document. Each author had 33 selector calls across 30 edits. No selection failed or returned an empty shortlist.

| Eligible edits only | Median | Author tokens | Document context bytes |
| --- | ---: | ---: | ---: |
| AxGen | 1.59 s | 50,448 | 169,800 |
| AxGen with Jev | 1.59 s | 37,493 | 70,469 |
| AxAgent | 5.09 s | 153,135 | 169,800 |
| AxAgent with Jev | 5.13 s | 100,906 | 48,038 |

Jev reduced author tokens on eligible edits by 26% for AxGen and 34% for AxAgent. With a flat rate per token, the break-even Jev token price for these edits is 18.6% of the Luna price for AxGen and 74.8% for AxAgent. Actual costs depend on separate input, cached input and output prices. These thresholds are estimates.

**Complex requests.** All four configurations passed the 12 complex creations and 18 complex edits per configuration. The 22-block edit required a new title, changing one weekday inside a note and changing a chart type. AxGen with Jev needed the full-context retry on all three repeats. AxAgent with Jev made two successful inspections across three repeats and produced the correct first patch every time. AxGen without prefetch also completed all three on the first try.

**Handoff reliability.** In a separate earlier run with the same 16 tasks, six of 96 AxAgent drafts failed before the responder because an actor returned malformed nested JSON. The revised actors return plain text. An Ax field transform constructs the fixed handoff and the responder still generates the final patch. The table reports a fresh complete run after that change. The two independent live chat checks also passed.

**Recommendation.** Keep AxGen as the default and consider Jev when reducing Luna usage is the priority. AxAgent can recover missing details inside a draft, but its extra calls did not improve final correctness on this sample. The workload is synthetic, includes only 16 distinct tasks, and does not establish parity on arbitrary documents or a production latency guarantee.
