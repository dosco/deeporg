# Local Blueprint packages

The first supported subset of [the design](../../docs/proposals/reusable-task-definitions-next.md) describes one role, one required skill, a published count and one read-only result. The two top-level JSON files are the bundled catalog and the round-trip fixtures. The separate [published count template](templates/published-count.json) lets authors teach a count without choosing an invoice or ticket report. Role, skill and metric names are slots to match locally. Only the selected publication defines the source, table, counted column and existing filters. The `before` window requires a local date column and an exclusive date. The `all` window retains every row in the published count.

`parseBlueprint` accepts only these typed requirements. The larger design example is future work. The parser has no access to accounts, credentials, executable documents, providers, storage or arbitrary operations. It rejects unknown fields and unsupported dependencies. Private transfers use the stricter report envelope described below.

## Try a local report

Open **Bots → Capabilities → Catalog** and choose **Try here** on either Blueprint. You need a bot that uses your access, a skill pinned to it, a published team or organization count you can read, and permission to use tasks and chat. A bot that runs as a service cannot take this assignment.

1. Choose the bot, skill and published count. Check the displayed calculation. For overdue invoices, choose a count that already excludes paid invoices, then select the due date column. A cutoff of March 2 includes March 1 and excludes March 2. For a ticket backlog, choose the count that defines open tickets in your account.
2. Set the maximum acceptable count. **Preview count** runs the published calculation with your current access. A result equal to the maximum passes. Previewing creates no task or chat message.
3. **Save task and post report** checks the mapping and result again, creates one open task and posts the result to your private chat with that bot. Repeating the same activation returns the existing assignment. **Run again** reads fresh data and posts a new report. Close the task to stop reruns. To reuse the exact same assignment after closing it, reopen the task.

The owner chooses what each slot means. A pinned skill is checked for access and changes. Its prose cannot change the arithmetic. The published formula supplies the filters, and the invoice check adds one bound upper limit. Dates use the source's comparison rules. On SQLite, check that due dates contain full ISO dates. Earlier SQLite mutations could cast a date to just its year. New writes preserve ISO values. Existing year-only values require correction from the original records.

The account, owner grant, access scope, package, profile, pinned skills, published definition and input choices are checked again on use. A changed dependency requires a fresh review. The assignment lives in the existing task snapshot. It starts as an on-demand check. You can review a schedule separately. Preview and reruns use the metric replay checks, the routine report's scalar reader and the task verification comparison. They call no model, change no business data and create no schedule.

## Teach and exchange a report privately

Teaching and import use the existing account or configuration store. Installations without this store can still run the built-in reports. A draft is private to the owner’s account, membership, access scope and namespace.

1. Open a saved built-in check and choose **Teach from this check**. DeepORG reads the current count without posting it. Enter a shareable name and choose a maximum. **Test correction** shows the verdict. **Save corrected draft** verifies the same count and target again. If anything changed, reopen the lesson.
2. For a draft you taught as an installation administrator, choose **Review export** and inspect the complete file before **Approve and download**. Account publishing rights alone do not authorize an external release. Choose a name and maximum you can disclose. The name must start with a lowercase letter and use at most 48 lowercase letters, numbers or single separating hyphens.
3. On the other installation, open **Import a Blueprint** in the catalog. Choose the original JSON file. DeepORG compares its exact dependencies and content digest and runs three synthetic checks locally. Inspection needs no internet, model, connector or business data. The publisher remains unverified.
4. **Save private draft** creates no active work. An exact duplicate returns the existing draft. For a different release with the same name, use **Manage releases** on the installed report. Choose **Try here**, select the recipient’s bot, pinned skill, published count and any date inputs, then review the result. You can override the suggested maximum. An imported draft cannot be re-exported.

The `deeporg.report/v1` envelope is limited to 8 KiB. It embeds the validated Blueprint and pins the bundled template by digest and its skill, metric and operation contracts by version. The file uses the field order emitted by DeepORG. Whitespace can change. The receiving installation rebuilds the supported release from its own template, the portable name and the suggested target. All fields must match. The synthetic examples cover equality, one over the limit and records on or after the cutoff. A digest identifies content. It cannot authenticate an author.

Local bot instructions, skill text, formula, source names, filters, dates, observed counts, approval tokens and identities stay local. The receiving owner must confirm that the selected published calculation actually represents the requested business concept. The release pins the contract for each slot. Local profile and skill revisions and the published calculation are pinned separately at activation.

## Draft with the Blueprint Agent

After a verified count appears in a private chat, ask “Turn the latest verified count into a Blueprint and flag counts above five.” The Lead hands the check to the Blueprint Agent, which replays the count using your current access. The reply shows the proposed name, maximum and count. Choose **Review and save draft** to check the details, then **Save Blueprint draft** to add it to My Blueprints. If the count changes before you save, ask for a fresh draft.

Choose **Draft with Blueprint Agent** on a verified count report in the bot's chat, or open **Blueprints → My Blueprints** and choose **Draft from a check or count**. Select a saved invoice or ticket check, a published count, or one of your tasks or routines with an active link to a published count. Describe the name and maximum you want. For example, “Call it queue-size and flag counts above five.” A saved check already has a maximum you can keep.

For a published count, you can also choose **Set the target manually**, enter a name and maximum, then choose **Test target**. DeepORG reads the selected calculation with your current access. Changing the publication or removing the link to the task or routine invalidates the review. If you select a routine, DeepORG leaves the original schedule, execution identity and delivery settings alone. Each adopter chooses a compatible published count, bot and skill, previews the result and decides whether to schedule the saved assignment.

The Blueprint Agent uses the configured model to propose the name and maximum. DeepORG reruns the selected count under your permissions and tests the proposed target using the same checks as **Teach from this check**. Review the result and choose **Save Blueprint draft**. If you edit the name or target, test the draft again before saving. The model receives your request, the kind of report and its current maximum. DeepORG handles the selected task, actual count and draft review locally. Manual teaching and replay work without a model.

### Draft a recurring Blueprint and policy together

In private chat, ask for a recurring Blueprint from a named published count or from the latest verified count posted in the thread. For example, “Turn this check into a recurring Blueprint. Check every 15 minutes in America/Toronto. Open a case above 10 and close it after two checks at 5 or less.” A draft from the verified check uses its bot and skill unless you request a different assignment. For a named count, include the bot and skill if the choice is unclear. A count with a private date cutoff needs a published count that defines the calculation you want to monitor.

The reply shows the calculation, bot, skill, thresholds, schedule and the proposed action. Open **Count and action policy** for the full record filters, changes and limits. A count-only monitor sends case updates to Inbox. Choose **Save and review monitor** to save the setup and see a fresh reading. Choose **Start monitoring** after reviewing it. If a proposed skill needs its bot owner’s approval, the card lets you send that request to Inbox first.

In **Blueprints → My Blueprints**, choose **Draft a recurring Blueprint**. Describe the work in one request. For a support backlog, try this example with names from your account.

> Have Support lead use Ticket triage to check Open tickets every 15 minutes. Open a case above 10 and close it after two checks at 5 or less. For tickets in the west region and support queue, raise priority from normal to high, then change status from open to escalated. Ask me about up to 3 records a day, 20 total, for 7 days.

DeepORG looks for a published count in your default database and a bot that can use the skill with your access. A named bot needs the skill pinned before the assignment can start. Your primary bot can use a visible skill for this assignment alone. If the match is unclear, the agent asks you to choose.

Exact names work locally. With [agent selection](../../CONFIG.md#blueprint-matching) enabled, a decision model can also match descriptions to available names. It receives the request and candidate names. The drafting model receives only your request. Neither model can save a selection or grant access.

If there are no eligible skills or the selection model rates every option unrelated, the agent can draft one. You can also choose **Draft and test a new skill**. Name a shared bot in your request or select it under **Bot for the new skill**. You can request the bot’s first skill this way. Without a named bot, the agent drafts a private skill for your primary bot.

Choose **Draft Blueprint and test skill**. A separate model call tries the proposed instructions on four sample counts. DeepORG checks the answers against the monitor at the threshold, on a breach, while a case stays open and when it can close. A fifth check compares the filters, ordered changes, limits and duration the model understood with the proposed policy. **Review test results** shows any differences. The tests change no business records. If a test fails, revise the request and try again.

Review the proposed instructions and tests within 15 minutes. The next step depends on the bot.

- **Your primary bot**. Check the approval box before saving. DeepORG saves the private skill in **Skills** and attaches it to the private Blueprint in one transaction. Sharing the Blueprint leaves the skill private.
- **A shared bot**. Check that everyone who can use the bot may see the instructions, including any filters, values and limits they describe. Choose **Request owner approval**. The bot owner sees the skill, tests and audience in **Inbox**. Your original request, live reading and permission review stay private. You can withdraw a pending request in Inbox.

The bot owner can decline or approve. If the owner cannot publish, an authorized publisher must also approve in Inbox. Publication saves the skill under the bot owner, gives it the bot’s existing audience and adds it to the bot in one transaction. Tasks pinned to the earlier bot version can pause for review. A change to the bot or its access while review is pending can require a new request.

Choose **Finish Blueprint setup** in Inbox within seven days of sending the request. DeepORG rechecks your access, refreshes the count and prepares a fresh policy review. Publication alone grants no business permissions and starts no monitoring. This works for editable bots published within the same account that run with the caller’s access.

**Improve an existing skill**

For a recurring count with an action policy, choose **Test and improve an existing skill** or ask in private chat. For example, “Test Ticket triage for a case that opens above 20 open tickets. Ask me before raising the priority on overdue tickets. Close after two scheduled checks at 10 or fewer. Improve the skill if it misses any of these rules.”

The agent runs the five checks on the current instructions. If they all pass, keep using that version. Otherwise the agent drafts a revision and tries the same checks again. You can compare the instructions and the answers. A revision that fails even one check cannot go to the owner.

Send the passing revision to **Inbox** within 15 minutes. The skill owner reviews it, even if someone else owns the bot. Private skills stay private. Shared skills keep their audience and require a publisher’s approval if the owner cannot publish. Everyone using the skill for new work gets the approved instructions. Running count assignments stay on their original version and still require current access. Return to **Finish Blueprint setup** to review your permissions and start monitoring.

**How a scheduled count can suggest an improvement**

Suppose a roastery tracks late batches. Its first scheduled check above five opens a case. The saved rules keep the case open until two scheduled readings in a row are back at three or fewer. The skill says to close after one. The Blueprint Agent tries sample readings against the skill, catches the early close and tests a correction. The actual monitor keeps using its saved rules throughout.

The first scheduled breach for an assignment and monitor configuration queues one private check. A manual refresh, a failed read or an in-range reading cannot start a check. A breach alone never justifies an edit. If the current skill passes, or the proposed correction fails any check, there is no request to approve.

The agent also checks what the bot may do when a case opens.

- **Alerts** can only notify the owner.
- **One assigned record** requires separate approval. For example, a skill that tells the bot to choose any open ticket would fail. The agent checks the original request without giving the model the ticket ID, field or values. Testing leaves that request alone.
- **Reusable policies** must match the filters, ordered changes, limits and duration in whole hours. An automatic change also needs a current grant, a confirmed breach, a one-row preview and a matching installation rule. The skill must explain how to verify the outcome and when to notify the owner. If only automatic clearance is missing, the bot must seek approval. If the permission ends, it must stop.

In **Inbox**, the review shows the fixes and who will see or use the update. **Send to skill owner** shares the proposed instructions, thresholds, policy details and test results for review. Open **Compare instructions** to read both versions or **Review test results** to see each sample answer. The agent leaves live readings, record keys and approval decisions out. The skill owner must approve, and the usual publishing rules still apply. Declining ends the suggestion. Publishing makes the approved version available to new assignments. Running assignments keep the versions they started with.

Open **Choose count, bot or skill** to specify any of the choices or change the time zone. DeepORG keeps your explicit choices and looks for the rest. The schedule uses your browser’s time zone by default. For a case that opens above a threshold, the threshold also sets the saved report maximum. If the case opens below a threshold, include a separate maximum for the report. For example, ask it to open below 10, recover after two checks at 15 or more and use 100 as the report maximum.

1. If you’re using an existing skill, choose **Review Blueprint and policy**. Check the count, bot and skill. **Change selection** lets you correct them. Review the schedule, recovery rules, record conditions, changes, limits and expiry. **Revise request** keeps your text. Drafting saves nothing.
2. Choose **Save and review monitor**. The console saves the private release and task, posts the count to the bot chat, saves a reusable policy in **My access** and creates a 30-day schedule. These saves are separate. If setup stops, review the saved items before retrying. You can finish configuring a saved task in **Running**.
3. Check the fresh reading. **Edit settings** requires a new review. Choose **Start monitoring** when ready. The first check can request approval in Inbox. The policy expires independently of the schedule. The [existing action policy rules](#reuse-an-action-policy) govern each plan, its limits and outcome checks.

### Describe an action policy

In **Blueprints → My Blueprints**, choose **Draft an action policy**. You can start before you have a saved check. For example, write the following request.

> For tickets in the west region and support queue, raise priority from normal to high, then change status from open to escalated. Allow three proposals per day and twenty in total for seven days.

Use one table in your default database. Include the exact conditions, each change in order, both limits and a duration. If anything is unclear, update the request with the missing details. The configured model receives the text you enter. DeepORG checks the selection locally, without sending the model the database schema, matching records, prior approvals or your other permissions.

Review the table, every condition, the changes, expiry and limits. **Revise request** keeps your wording so you can try again. **Edit policy** opens the same fields as My access and requires a new review. Drafts start with Inbox approval. Only you can select automatic execution for a single change, subject to installation rules.

**Save policy** creates a private permission in My access. To use it, open **Running** and choose the policy under **When the threshold is breached** while setting up a scheduled count. You still review and start that monitor separately. See [Reuse an action policy](#reuse-an-action-policy) for matching, approval, verification and recovery rules.

## Schedule a published count

For example, check the number of orders waiting to ship every hour. Open a case above 20 and close it only after two consecutive hourly checks at 10 or fewer. A count of 15 keeps an existing case open and resets progress toward recovery. It also leaves a healthy queue alone.

1. In **Blueprints → My Blueprints**, draft from a published team or organization count, or open a count Blueprint you already have. Use **Try here** to select your bot, pinned skill and calculation. Preview and save the task.
2. Choose **Set up monitoring** on the saved task or under **Running**. Select **Above the threshold** or **Below the threshold**. The monitor starts with the report’s maximum as a suggestion. You can choose a different threshold without changing the report. Equality never opens a case.
3. Set the recovery target and choose 1 to 30 checks. For an upper limit, the count must reach the recovery target or lower. For a lower limit, it must reach the target or higher. The recovery target can equal the opening threshold.
4. Choose an existing time-limited schedule or **Create a 30-day schedule**. Pick a frequency or a five-field cron expression and an IANA time zone. An existing watch keeps its own schedule and time zone. The reporting time zone determines the date shown on the reading. Creating the watch does not start the monitor.
5. Choose **Review calculation and policy**. Verify the calculation, count and thresholds, then **Start monitoring**. The first reading can open a case immediately. Each assignment has its own review, schedule and outcome history. Several assignments can use the same watch.

Under **Running**, open the report to check progress, run a fresh check or stop monitoring. For a single-check recovery, a fresh manual check can close a case. For longer recoveries, only distinct scheduled readings advance the sequence. A failed reading or a count outside the recovery range breaks the sequence. Stopping keeps the watch and any open case. A new review can replace the schedule, but an open case keeps its original targets. Stop monitoring before closing the task if you plan to reopen it later.

The scheduled Blueprint worker reads the saved count, including any fixed date cutoff, without calling a model. By default it only notifies the owner in Inbox when a case opens or recovers. A shared report carries the suggested maximum. Each adopter sets the monitoring rules, schedule and permissions locally. Editing a draft leaves earlier assignments pinned. The watch uses the current owner's membership and the reviewed calculation. Losing the publication, bot, skill or watch prevents further verified readings.

### Post a count to a conversation

Choose your primary bot and one visible skill for the task, or choose a specialist and one of its pinned skills. In **Conversations → People and bots**, add the same bot. In **Blueprints → Running**, open the scheduled count and choose **Post here** for each conversation. Use **Stop posting** to disconnect one conversation while monitoring continues.

Starting with the next manual or scheduled check, everyone who qualifies sees the published metric name and number. The service needs a fixed role and a publication it can verify for every member, including offline. Use an organization count when team membership depends on sign-in claims. Counts with an extra date cutoff stay private. Thresholds, cases, approvals and permission issues stay with the owner. If participants change, review the audience and link again. See [Bots, threads and tasks](../../docs/THREAD-TASKS.md).

### Request a record change on a breach

For example, when more than 20 orders are waiting to ship, raise the priority of a specific dispatch queue from normal to high. You can attach this action when the count and the record are in the default database. The membership needs a fixed data role, permission to update the field and Inbox approval access.

1. In **My access**, delegate a task to yourself. Leave the teammate and schedule empty. Choose **Read one field and ask before changing it**. Set the record key, field, current value, proposed value and expiry. Review the permission.
2. In the count's monitoring setup, choose that permission under **When the threshold is breached**. Confirm the record, change, expiry, schedule and thresholds. The first reading, a scheduled check or a manual check can trigger an approval request. A preview spends no permission.
3. Review the proposal in **Inbox**. Before applying it DeepORG checks your current permission, the active assignment and the open case. It rechecks the breach on the same database snapshot as the update and verifies the new field value before committing. If the count has moved between the opening and recovery thresholds, the case stays open and the change cannot run.
4. Check **Running** for the action result and separate recovery progress. One delegated change allows one proposal. A rejected, expired or previously used proposal cannot be reused for a new case. To attach another change, stop the monitor and review a new permission. Stopping makes a pending approval unusable and preserves the case's recovery target.

### Reuse an action policy

A support team checks its backlog every hour. When more than five tickets are open, it wants to raise the priority of open tickets in the west support queue and then escalate them. The published count sets **when to act**. The action policy selects **which records qualify** and **what can change**. The count can cover a larger population or another table in the same default database.

1. In **My access → Delegated tasks and temporary access**, select **Create action policy**. Choose the default database and the `tickets` table. Enter `region` equals `west`, then **Add condition** for `queue` equals `support`. All conditions must match. Use up to six distinct fields with exact text values.
2. Set `priority` from `normal` to `high`. Choose **Add step** to change `status` from `open` to `escalated`. DeepORG checks both starting values before proposing the plan. You can specify up to six ordered changes on one record. Keep condition fields and the primary key out of the steps. Repeated changes to one field must continue from the preceding value without cycling back.
3. Choose an expiry within 90 days, a daily limit (1–50 per UTC day) and a total (1–1,000). Review and save the policy. Saving spends no uses. For a single change, **Ask me in Inbox** is the default. Automatic execution also needs an installation rule allowing `data.update` on that table for one row.
4. In the scheduled count, choose the policy under **When the threshold is breached**. Review the count, schedule, recovery target, steps and limits before starting. You need a fixed data role, scheduling and Inbox access, read access to the fields and current update rights for each change. The first check, manual checks and scheduled checks can all find matches. DeepORG checks records in primary key order, skips records you cannot update and stops if the selection is incomplete or exceeds 500 matches.
5. For a plan, [Goal planning](../../docs/GOAL-PLANNING.md) must have registered actions that produce exactly the requested steps in order. DeepORG skips a different route, including a shortcut. You approve one plan per record in Inbox. Each proposal consumes one use across all monitors, even if rejected or expired. The same case cannot request the same record twice under that policy. Pending or uncertain changes block duplicate requests.
6. Open **Running** to see the last count, recovery progress, outstanding approvals, interrupted plans and verified results. Each step commits separately. Before the next step, DeepORG rechecks the breach, permission, conditions and expected intermediate values. If the plan stops, earlier changes remain committed. **Resume reviewed steps** in Inbox checks receipts and continues only the approved route when still allowed. Recovery of the count is a separate check.

Revoking a policy in **My access** prevents further changes. Sharing a Blueprint leaves the policy with its owner.

Run `go test ./serv -run '^TestBlueprint(AgentPolicy|AgentRecurring|Recurring|RecordPolicy|Policy)' -count=1` to exercise setup, shared watches and allowances, duplicate delivery, approval rollback, verified changes, recovery, publication withdrawal and separate memberships.

## Share a report inside your account

Open **Blueprints → My Blueprints** and choose **Share Blueprint** on a draft you taught. Select a coworker by account email or membership ID, choose a team you can publish to, or select **Everyone in this account** if you are an account admin. Review the name, suggested maximum and synthetic examples, then confirm. Publishing an updated version to the same audience requires a fresh review.

Coworkers and team members find their releases under **Blueprints → Team**. Account-wide releases appear under **Organization**. Choose **Try here**, review a private copy and give it a different name if needed. Saving opens the report setup. Choose a bot, pinned skill and published count you can use, then preview and save the assignment. The copy records the shared release it came from. Private definitions, bot references, source bindings and assignments stay with their original owners. Recipients use their own data permissions.

The sender can withdraw a direct share. Team publishers can withdraw a team release, and account admins can withdraw an account-wide release. Withdrawal removes the release from discovery and prevents new copies. Existing private copies and assignments keep their reviewed version and check the current owner’s permissions each time they run. Direct shares follow the recipient's exact account membership. The catalog uses the same installation store as the account directory so adoption and membership changes can be serialized.

### Suggest a correction and update a private copy

Open a shared report in **Team** or **Organization** and choose **Suggest a correction**. Enter a proposed maximum. You can edit or withdraw your suggestion while that shared version is current. The original publisher can choose **Review correction**, open **Corrected definition** for the report and sample checks, then choose **Publish correction**. The publisher's private draft keeps its own target.

When a new shared version is available, open your private copy and choose **Manage releases → Update from shared release → Compare releases**. When both you and the publisher changed the maximum, choose **Keep local maximum** or **Use incoming maximum**. Choose **Update private copy** to apply the comparison to the same copy. Saved tasks keep the definition and inputs they originally reviewed. Changes to the shared release or your audience access require a fresh comparison.

### Review shared versions and adopters

Publishers and account admins with authority over the audience can open **Release history and adopters** on a shared Blueprint. Select a version to see its recorded adopters. A member is counted once for a version, even if they start several assignments. A person who leaves and rejoins has a new membership, so the earlier adoption remains attributed to their original membership. Adoption tracking covers confirmed copies, updates and starts once recording is enabled.

Choose **Compare with current** on an earlier version to review the changed settings. **Publish reviewed version** publishes those settings as a new version for the same audience. The same review can restore a withdrawn release. Withdrawal hides the offer from recipients, while managers can still review its history. These actions change the definition offered for future adoption. Existing tasks and monitors keep their pinned definitions, local settings, approvals and receipts.

**Blueprints → Running** shows your own report and workflow assignments alongside your Revenue Operations monitor. Reports show recorded checks and how many met the target. Workflows show team verdicts, approval requests and verified outcomes. Revenue Operations shows recorded checks, recovered cases and verified payments. With model usage tracking enabled, a count assignment also shows calls and tokens used by the Blueprint Agent to draft from that check during the last 48 hours. Drafting usage is separate from running the deterministic check.

## Manage installed releases

Open **Bots → Capabilities → Catalog** and expand **Manage releases** on a private report. Each release has a content digest. The catalog shows its first 12 characters. The version alongside the title identifies the template contract, so two releases can show the same version and have different digests.

- **Change suggested maximum** sets the default for new checks. If you taught the original report and have installation admin access, you can review and export the new definition. Imported reports and forks stay private.
- **Update from a file** compares an imported report with another file of the same name. The local validator rebuilds the template and checks its role, skill, count, result, dependencies and examples. A change to those requirements needs a separately named report. The publisher remains unverified.
- **Create private fork** gives a report its own name and target. The copy retains its original parent name and digest. It starts with no assignments or access of its own. Choose **Compare with original** to review a later change to the parent.
- **Roll back definition** selects an earlier target and its source baseline. It creates another entry in local history. It cannot reverse a payment, dispatch change or message.
- **Retire Blueprint** removes the report from use. The catalog retains its history and offers **Restore retired Blueprint**. Both operations leave bots, skills, tasks, watches, approvals and receipts in place. Restoring allows manual checks again under current permissions.

Choose **Compare releases**. If both the local and source targets changed, choose **Keep local maximum** or **Use incoming maximum**. The review names the action you can take, such as **Update private copy** or **Retire Blueprint**. Open **Release comparison and checks** for the full comparison. The server checks the comparison again. A concurrent edit requires a fresh comparison. If you lose the response, reopen the catalog to check the current digest and history. Repeating the same confirmed request after a successful save cannot create another revision.

For an updated maximum, **Try the new maximum on my work** shows whether each checked open assignment would pass its reviewed maximum and the proposed one. For example, a ticket report with one open item misses a maximum of zero and passes a maximum of nine. The service uses the same fresh Core count for both verdicts, with the assignment's published definition and exact date cutoff. An unavailable pin or count stays unknown. The preview scans up to 100 open report tasks and checks at most 12 matching assignments in the current owner's account and namespace. It creates no work and the release review authorizes only the catalog change. Create and review a new assignment to use the new maximum.

Saved tasks continue to use their original digest, bot, skill, calculation, dates and maximum. **Run again** still checks access and dependencies. To reuse those inputs for a new assignment after an update, choose **Preview with current release**. Review the fresh count before saving. The earlier task remains available. Editing inputs clears the preview. Restoring an earlier definition does not revive an unused approval to save a task.

This lifecycle covers the private `deeporg.report/v1` library. Built-in actions and Revenue Operations keep their existing controls. Each owner’s private library stores definitions and compact history together, with a 60 KiB limit on new changes. If it fills up, the current definitions and history remain intact and retirement stays available. Run `go test ./serv -run '^TestBlueprintRelease' -count=1` to check recovery, revision races and isolation.

## Publish and curate signed reports

**Bots → Capabilities → Catalog → Blueprint Exchange** shows the releases that this installation’s administrators have approved. The Exchange starts empty. A file can travel from one installation to a second and then to a third without contacting the author to set up the report. The receiving administrator must have an independently verified publisher name and public key. The catalog is installation-wide. Adoption and assignment remain private to each owner.

### Publish a report

1. An installation administrator teaches a report in their own private library. Imports and private forks cannot be signed as original work. Publication requires a configured store encryption key and permission to manage the library.
2. Open **Publish to Blueprint Exchange**, enter a stable lowercase publisher name such as `northwind`, and choose **Review external publication**. The first review creates a random Ed25519 signing key for this installation. The service stores its seed encrypted under a separate key derived from the installation secret. Protect that secret and the installation store together. Cloning both also clones the signing identity.
3. Check the exact name, maximum, template, dependencies, tests, public key and redistribution terms. Only publish a report you are authorized to distribute on those terms. **Authorize distribution and sign** is a separate decision from a team publication or ordinary file export. It lists the release here and makes the signed JSON available for download. No network upload occurs.
4. Give recipients the signed file. Provide the publisher name and public key through a separate trusted channel. Keep the same name for this installation’s key. To issue an update, change the taught report’s suggested maximum and review publication again. The catalog assigns the next release number.

### Verify and adopt a file

1. The receiving installation administrator opens **Curate a release or withdrawal**. Enter the expected name and the 64 hexadecimal characters of the public key obtained separately. Do not use the file itself as the source of trust. Choose the signed JSON file and select **Check signature and examples**. A valid signature establishes which key signed the content. The administrator establishes who owns the key.
2. Review the contents and choose **List for this installation**. A matching template and all required contracts must be available locally. Each report name stays bound to its publisher key and template. A version cannot be replaced with different content. Admins can download the unchanged signed release for another installation under the included terms.
3. A member searches the Exchange by report, metric or publisher. **Inspect verified release** reruns the checks. **Save private copy** creates no tasks, permissions, watches or approvals. Open **Try here** on the private copy to bind local inputs and review a live count. No customer records, account IDs, observed results, bot prompts or usage statistics are included in the signed file.
4. To compare a newer verified release, open **Manage releases → Update from Exchange** on the installed copy. An unsigned file cannot replace a signed source. Resolve any conflict before confirming. The current and historical definitions retain their source version and digest. Customized values belong to the local copy.

### Withdraw a release or report a problem

**Report a problem** records a category for local installation administrators. Repeated reports in the same category are grouped. **Local audit and reports** shows the categories, dates, public key and full source digest. **Remove locally** hides the release from new users of this installation. Neither operation sends a message to the publisher.

The publishing owner can choose **Withdraw release**, review the exact release and sign a withdrawal notice. Distribute that signed file to other administrators, who verify it through the same curation flow. Until a recipient imports the notice, an offline installation cannot know about the withdrawal. A removed or withdrawn version cannot be relisted or adopted, and an older version does not automatically become current. Existing owners see a notice on their private copies. They decide whether to retire them. Saved tasks and approvals remain untouched.

### Verify the implementation

The `deeporg.exchange/v1` file wraps the original `deeporg.report/v1` report and is limited to 8 KiB. The signature covers the canonical envelope excluding the signature itself. The receiver rebuilds the expected dependencies and synthetic examples, checks the content digest and runs the expectation evaluator. The three cases exercise equality, a count above the target and records at or after the cutoff. They cannot verify the meaning of the recipient’s own data. The local catalog stores at most 24 releases and 60 KiB, including history and withdrawals. Signing key rotation and online discovery are outside this release.

Run `go test ./serv -run '^TestBlueprintExchange' -count=1`. The three-installation test covers independent curation, transfer through another administrator, private adoption, a local task, a conflicting update, abuse reporting, withdrawal and continued operation of a pinned task. The validation tests also reject unsupported dependencies and incorrect example results signed with a valid test key.

## Coordinate a dispatch check

Open **Bots → Capabilities → Catalog → Dispatch checks** in an account with a review team. Both participants need access to bots, skills, tasks and reviews. Each chooses a bot that uses their own access and a skill pinned to that bot. A service bot cannot take either role. Access to a shared bot does not transfer its owner's permissions.

1. Shipping selects a source and a queued south dispatch by number. Choose payment or packing, assign that role to a local team and review the question. Sending it creates one private Shipping task. The team's reviewers see the question and dispatch number in **Inbox**. The request expires after 24 hours. Repeating it while active returns the existing check.
2. A different member with team review rights selects their bot and checks the evidence privately. Finance supplies the invoice number. Where the database has no dispatch link, Finance must explicitly verify the mapping. Matching numbers alone prove nothing. An existing contradictory link cannot be overridden. If the mapping is unknown, leave the number blank. The warehouse checks packing directly on the dispatch.
3. **Share result** checks the same evidence again and records a separate task for the reviewer. Shipping receives a notification. **Recheck result** in Shipping's Inbox reads the business data under the respective current permissions and checks both task revisions. It returns only a missing link, unavailable evidence, a reason to wait or a clearance. The reviewer can withdraw the answer. It expires after 15 minutes or at the original deadline, whichever comes first. A changed answer requires a fresh review. Cancel the old request to start again. Closing either task invalidates its answer.

These [local definitions](../blueprint_protocol.go) use a single database with positive numeric keys. Shipping needs `dispatches.region = south` and `dispatches.status = queued`. Finance reads `invoices.status` (paid or unpaid) and `dispatch_id` when present. The warehouse reads `dispatches.packing` (packed or pending). Other values cannot clear a dispatch. A definition selects one terminal check. It cannot call another protocol or grant a write.

Direct checks use no model. **Suggest a check** sends only the description and candidate topics to the configured review model, subject to the normal usage budget. The person still selects the dispatch and confirms the team. For a scheduled safety inspection, the suggestion can preview a single configured `holdSouth` goal step on that dispatch. Nothing is approved or applied. No background conversation listener is installed.

### Reproduce the language evaluation

With `OPENAI_API_KEY` in the environment, run the following from the repository root. This makes paid model calls on synthetic descriptions.

```sh
GJ_REVIEW_LIVE=1 GJ_AGENT_SELECTION_REVIEWS=false GJ_REVIEW_MODEL=gpt-6-luna \
  go test ./serv -count=2 -v -timeout 5m -run '^TestLiveBlueprintRouting$'
```

The [six scenarios](../blueprint_live_test.go) cover the three original S8 questions and three paraphrases. The model chooses a topic. The test supplies the local dispatch selection, reviewer choices and explicit mapping where applicable. It scores the resulting decision, explanation and unchanged dispatch rows separately. This tests a guided handoff. The old combined prompt remains retired.

## Propose a guarded change

These two built-in actions use the default database and namespace, positive numeric `id` keys and an installation store shared by the account directory and approvals. The owner needs the normal data and agent update rights, approvals, tasks, bots, pinned skills and reviews. Ticket recovery also needs [Core’s receipt storage](../../core/DATA_OPERATIONS.md#recover-an-interrupted-goal).

In **My access → Delegated tasks and temporary access**, choose **Read one field and ask before changing it**. Create a manual permission for your own use for each change below. Give it a short expiry. Each proposal reserves one use per permission and waits for you to review it in **Inbox**. Repeating a request uses the original proposal. A rejected request still counts. The Blueprint cannot borrow someone else’s permission or a scheduled grant. Its checks apply to this workflow. They do not change the database rules for other edits.

### Hold a dispatch

Create a permission for `dispatches.status` from `queued` to `held` on the dispatch. After Finance shares a clearance, open the outgoing request in Inbox, choose **Recheck result**, select the matching permission and choose **Propose hold**. Review the exact change before approving.

The dispatch must still be queued in the south and more than one dispatch must be queued across all regions visible to Shipping. DeepORG checks the link and payment under Finance’s access and checks the dispatch and queue under Shipping’s access in the business write transaction. The clearance and both tasks must still be current. Shipping sees no invoice details. After a successful hold, a separate count records whether the queue is down to one or fewer. The task stays open even if the count passes.

### Escalate a ticket

Register these [goal actions](../../docs/GOAL-PLANNING.md) on `tickets` and create the corresponding two permissions for one ticket.

| Action | Required state | Only change allowed |
| --- | --- | --- |
| `prioritizeTicket` | Open with normal priority | `priority` from `normal` to `high` |
| `escalateTicket` | Open with high priority | `status` from `open` to `escalated` |

In **Bots → Capabilities → Catalog → Ticket escalation**, select the bot, pinned skill, open task and both permissions. Choose **Propose escalation**. If Core finds a cheaper route outside these permissions, DeepORG declines it. An already satisfied goal consumes no permission. Review the steps in Inbox.

Each step commits separately. If a permission ends after the first step, the ticket can remain open with high priority. Core uses receipts to identify completed work. After an interruption, review the remaining steps in Inbox. An unchanged route can resume within its deadline. A changed route requires a separate approval and can only use the original transitions. Never repeat an unconfirmed effect manually.

## Combine a team check and a delegated goal

Open **Blueprints → My Blueprints → Choose workflow steps**. Choose a payment or packing check and the intended outcome. A report-only workflow returns the team's limited verdict. Payment can lead to a reviewed dispatch hold. Either check can lead to a reviewed escalation of a linked ticket. Ticket escalation can also stand on its own. **Review workflow** shows the order, dependencies and outputs. **Share Blueprint** reviews the same definition for your chosen audience. Local dispatches, teams, bots, ticket grants and approval evidence stay with their owners.

Recipients choose **Use workflow** in the shared library and fill in their local bindings. For a linked escalation, the requester rechecks the team result in Inbox, then selects their own bot, skill and both grants. The ticket must have a readable `dispatch_id` linking it to the exact dispatch in the same database. The goal uses the original shipping task as its work record.

DeepORG checks the link and fresh verdict in each business transaction before changing the ticket. It separately checks each transition, grant and approval. An interrupted goal keeps confirmed steps in Core's receipts, so a later resume can continue from them while the evidence and approval still hold. The shipping requester receives the verdict and ticket outcome. Finance keeps its invoice evidence in its private review.

## Monitor overdue receivables

Open **Blueprints → My Blueprints → Revenue Operations → Open portfolio**. The same setup is available from the Bots capability catalog. The bundled release `revenue-operations/1` supports one private monitor per account membership in the default namespace. Assign a bot and one of its pinned skills to Billing, Account review and Collections. A bot can fill several roles. All three use your current access. Changes to the assignments, permissions or schedule can pause monitoring until you review the setup again.

With a running monitor, choose **Share Blueprint** and review the suggested overdue age and percentage for your chosen audience. The recipient opens it from **Team** or **Organization** and chooses **Set up monitoring**. They bind their own bots, tables, reporting currency, time zone, schedule and reminder policy. The preview checks those bindings and reads the recipient's data. Starting saves a private monitor pinned to the reviewed shared release. A later withdrawal prevents new starts from that release. Active monitors continue to check their own bindings and permissions.

Open **Blueprints → Running** to see your monitor's next scheduled check, open case, reasons a check needs attention and verified outcomes. Existing monitors appear here with their original cases, schedules and review requests.

Enter a local `source.table` for each input. They may be in different databases. Each must be a physical table with a single `id` primary key. Use positive integer identifiers, ISO dates such as `2026-06-08` and uppercase ISO currency codes. Amounts use hundredths of a currency unit.

| Input | Columns besides `id` | How DeepORG uses it |
| --- | --- | --- |
| Invoices | `customer_id`, `due_date`, `balance_cents`, `currency`, `status` | An `open` invoice must have a positive balance. A `paid` invoice must have a zero balance. Its ID must also be the billing provider's invoice ID if you enable sends. |
| Customer checks | `customer_id`, `dispute`, `support` | Provide one row per customer. Both checks must say `clear` for a draft. Missing matches and open cases need private review. |
| Daily rates | `day`, `base`, `quote`, `rate` | Supply one positive direct rate per foreign currency for the reporting date. A rate of 1.125 from EUR to USD converts €100 to $112.50. |
| Payments | `invoice_id`, `amount_cents`, `currency`, `status` | Supply at most one cumulative row per invoice. Any matching row blocks a reminder. Only a `settled` payment in the original currency covering the tracked balance can verify a paid invoice. |

Choose your time zone, age and threshold. With the defaults, a bill exactly 30 calendar days overdue is excluded from the overdue amount. A bill 31 days overdue counts. The check divides overdue balances by all outstanding balances using the same local day's rates. It compares the unrounded share to the threshold. At 5% or more, the default policy opens one case and ranks eligible drafts by converted balance.

Choose a time-limited watch or create a 30-day schedule at 9 AM local time. Review the calculation and reminder policy before starting. Each wakeup and **Check balances now** rereads the full visible portfolio, so the next check can catch changes missed between events. Stop and review a new schedule to renew. Stopping leaves the watch in place and preserves open obligations and the day's usage. During a case, keep the same input tables, currency, time zone, age and target.

**Drafts only** keeps messages private. To offer **Approve each reminder in Inbox**, enable connector writes and select an account or installation MCP connector with approval mode and a selected write tool named `send_invoice_reminder`. It must accept exactly two string fields, `invoice_id` and `message`. The provider resolves the recipient. Confirm that the provider and invoice source use the same identifiers. Choose a daily limit of 1–50 requests. Request a review for an individual draft, then decide in Inbox. DeepORG rechecks the evidence and connector before sending. A change can invalidate a pending review. Check the provider directly if delivery is uncertain.

An invoice disappearing, a write-off or a successful send cannot prove payment. Each check revalidates all tracked payments until recovery. If a settlement is reversed while the case is open, that invoice needs evidence again. The case closes once every tracked invoice has current payment evidence and the measured share is below target. An empty denominator is unknown. Missing rates, duplicate joins or incomplete reads prevent action. Each read is limited to 500 visible rows and 2 MiB after filtering rates by date and reporting currency. Reads use the owner's access, so choose inputs that cover the intended portfolio. Separate systems can change between checks and delivery.

The last 20 cases show payment counts, approval requests and model cost. The checks and messages use fixed rules and templates with zero model calls. Separate provider and watch costs are excluded. Run `go test ./serv -run '^TestBlueprint(Revenue|StandingRevenue)' -count=1` for local examples including separate recipient scopes, two databases and a simulated connector.

## Monitor ticket SLA deadlines

Open **Blueprints → My Blueprints → Ticket SLA → Open monitor**. Choose a Support bot and one of its pinned skills. Enter the ticket source and table, a threshold and your time-limited schedule. You can use an existing schedule or create a 30-day watch that checks every 15 minutes. The setup, preview and **Running** view are the same ones used for Revenue Operations.

The SaaS Ops example uses `app.support_tickets`. The monitor requires a table with a positive integer `id` primary key and the columns `opened_at`, `sla_due_at`, `status` and `resolved_at`. A ticket with status `open`, `pending`, `in_progress` or `escalated` breaches at its deadline. The default threshold is one breached ticket. Each check uses the owner's current source access and covers up to 500 tickets in total. It includes unresolved tickets and any tickets still tracked for resolution evidence. Older closed or resolved tickets outside the case do not consume that limit. A larger queue or an unrecognized status prevents a verified reading.

**Drafts only** keeps escalations private. To request an escalation, select an account or installation MCP connector in approval mode with the selected write tool `escalate_ticket`. It must accept the string fields `ticket_id` and `message`. The connector handles the on-call destination. Choose a daily request limit and decide each request in **Inbox**. DeepORG rechecks the current breach and the selected connector before sending. An escalation receipt records the send. Recovery requires the tracked ticket to be present with `resolved` or `closed` status and a valid resolution timestamp. If a ticket disappears or its deadline moves, the case still needs resolution evidence.

Share an active monitor through **Share Blueprint**. The release carries the suggested threshold. Each adopter reviews their own bot, ticket table, schedule and escalation policy. Their monitor is pinned to the adopted release. The publisher and adopters each see their own cases and outcomes in **Running**.

## Migration inventory

The earlier collaboration work is in a separate preserved checkout based on `89e050b59` with uncommitted files. Keep the current installation store, authorization and workers. Port the behavior and tests from each area when its prerequisites are ready.

| Earlier behavior | Current owner and remaining dependency |
| --- | --- |
| S0 baseline and safety cases | Run the existing catalog, metric, task, permission and goal suites plus the [dispatch probes](../../docs/proposals/testdata/task_definitions_test.go). Keep the live evaluation separate. |
| S1 investigation advice | Current profile skill loading and publication check access. A read-only count needs no investigation prompt. |
| S2 continuing work | B5 uses an existing watch as a clock and rechecks the portfolio under current owner access. |
| S3 objectives | B5 checks the earlier EUR and USD conversion example and a fixed joined overdue percentage. General user-authored formulas remain separate. |
| S4 participation | Keep existing thread ownership, visibility and consent. Proactive participation needs the decision model and conversation checks in B3. |
| S5 planning | B4 uses transactional evidence checks on the dispatch and Core’s per-step checks and receipts for tickets. Cross-source atomic conditions remain blocked. |
| S6 requests between owners | B3 uses a local protocol catalog, team Inbox, private tasks and expiring verdicts. Both owners and the mapped records are checked again on use. |
| S7 teaching | Reuse the verified example and cutoff behavior of `task_teaching.go`. B2 replays the original check and corrected maximum before saving an immutable private draft. |
| S8 combined prompt | Remains rejected. Preserve missing-link, unpaid, paid and wrong-region cases. Passing a deterministic test cannot replace the live decision evaluation. |

Run `go test ./serv -run 'TestBlueprint|TestWorkMetric|TestWorkspaceSkillPublication|TestGoalApproval|TestTaskImmediateVerification|TestConnectorWriteApproval'` and `go test docs/proposals/testdata/task_definitions_test.go` from the repository root.
