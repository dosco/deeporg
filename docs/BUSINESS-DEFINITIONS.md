# Catalog definitions, community knowledge and verified calculations

Use a catalog definition to explain a table or column to people who
share an access label. A definition can also give a recurring question
an exact calculation. The catalog keeps the definition and its revision.
The database supplies the answer each time someone asks.

## Community knowledge

Use **Operating context → Community knowledge** to explain local terms
and practices for your access label. For example, a congregation might
explain when a welcome circle meets, a nonprofit might define a volunteer
shift, and a virtual collective might explain who facilitates a discussion.

1. Choose **Suggest knowledge** here or beside a chat answer. When you
   start from **Wrong**, only the correction you type fills the form.
   Review the category, name and meaning. Leave out private or restricted
   information. Everyone on this label with read access to shared
   knowledge can see a published entry.
2. Choose your review team and **Send for review**. Another member on
   this label opens the same panel and chooses **Approve for publication**.
   A publisher releases that exact version. One person can both review and
   publish someone else's suggestion. Authors can withdraw their proposals.
3. Use **Suggest correction** to revise an entry. The published version
   remains active until a replacement is published or a publisher retires
   the entry. Rejected and pending suggestions stay out of agent context.

Community entries use the existing definition review process and share
its name and storage limits. They require an active label and artifact
permissions. A catalog card is optional for the platform, so a group can
share vocabulary without connecting a database table. Use a catalog
definition for calculations and column meanings. A community entry
cannot change permissions, source units, currency or reporting dates.

## Ask someone who knows

If a missing local fact blocks a task, the lead can prepare a private
question. A worker can flag a gap while checking a source. For example,
a count in cents still needs evidence of its currency. A personal display
preference cannot supply that evidence.

1. In a private chat choose **Ask about shared knowledge**. Scheduled
   drafts appear in the owner's Inbox. Check the question, remove private
   details and choose a team. Only **Send question** shares it.
2. A reviewer on the same access label can answer, ask for context or
   redirect the question to another eligible team. A redirect clears
   any follow-up context. The original conversation stays private.
3. Choose **Continue in chat** to use the answer for the current task.
   To share a local practice, choose **Suggest as shared knowledge**.
   Edit the wording before sending it for independent review. The
   reviewer and publisher can open the proposal from their Inbox.
   A future run sees the published entry after checking access again.

Routing checks visible publication ownership, team subjects and previously
resolved questions first. The optional decision model scores eligible
teams against the question. To use Jev, set `agent.selection.reviews` to
`true`, the selection provider to `typesafe`, model to `jev-latest` and
`api_key_env` to `TYPESAFE_API_KEY`. Ambiguity, disabled selection and
model errors leave the choice with the requester. The model cannot send
a question or approve a publication.

An outstanding factual question can be reused by its requester on the
same label and account. Matching ignores case, extra spaces and a final
question mark. A routine keeps its own outstanding request so its
continuation stays tied to that exact watch.

## Check evidence and restore a publication

**Contributors and sources** shows contributor references and available
dates for each stage. The supporting reference is shared with readers of
the publication. A linked document keeps its own permissions. Reviewers
and publishers must be able to read the selected revision. The service
keeps private question text, document contents and identities out of
the published agent context.

Check guidance after six months, after the linked document or visible
schema changes, or when units disagree. Different wording in the
organization's terminology for the same name also prompts a check.
Flagged formulas lose automatic calculation until verified. Use
**Suggest correction** to submit the current wording again or revise it.
Fresh database evidence and source measures take precedence.

Use **View history** or find a retired entry by name. **Propose this
version for review** creates a fresh proposal from the selected text.
Review and publication are required again. If a linked document has
changed, submit a correction with the updated source instead.

## Publish a definition

1. Set up an account team with review and publishing rights. The author
   and a second person who can review and publish must have the same
   access label and access to the relevant data. Separate people can
   handle review and publication.
2. In **Catalog**, open a table or column and select **Propose definition**.
   Choose the review team and enter a name and meaning. You can describe
   what one row represents, units and interpretation, link a related card,
   and add a calculation.
3. Choose **Send for review**. For a calculation the service runs a read
   as the author. A proposal that fails this check cannot be saved.
4. Another team member opens **Catalog → Definitions and quality checks**.
   **Calculate now** checks the current result under that person's access.
   **Approve for publication** records the review. **Publish** makes that
   exact version available to people on the label who can see the source.
   The author cannot approve or publish their own proposal.
5. Use **Suggest correction** to propose a replacement under the same
   name and team. The previous version stays active until publication.
   Authors can withdraw drafts, reviewers can reject them, and publishers
   can retire live definitions.

## Find missing definitions

Open **Catalog → Definitions and quality checks**. The console checks the
current label's visible catalog when opened and refreshes every minute
while open. It lists up to 100 findings with a total count. Look for
undefined tables, numeric fields with no known unit, conflicting units,
proposed changes, and definitions published more than six months ago.
A team member can see a warning when a visible card's calculation or link
can no longer be verified. These checks do not measure the freshness of
individual data rows. A review reminder leaves the published version intact.

Open a table or column and choose **Draft with agent**. The configured
lead model sees the selected table or column name and up to 32 visible
field names and types. The request excludes records, conversation history
and private notes. It returns a suggested term, meaning and a question
for a person to resolve. Edit or discard the suggestion. Saving requires
**Send for review** and publication still requires a second person.

## Example

For the subscriptions table, call a definition **Active recurring revenue**.
Explain that each row represents one subscription and that past-due
subscriptions are excluded. Enter the following calculation.

```text
sum mrr_cents on subscriptions where status = active
```

Ask “What is active recurring revenue?” to run the approved calculation.
The answer identifies the definition and the query appears in the action
trail. A breakdown by plan or a comparison over time still needs the
agent to plan the relevant queries. A private chat can also have an
explicitly selected personal or team calculation. Those choices retain
their existing precedence.

Calculations start with a sum or count and optional equality filters. For example, `count orders where status = open` counts
the primary key. The service binds the calculation to the catalog and
checks the database aggregate. It rejects arbitrary query text, ambiguous
tables, incompatible types and results that cannot establish one amount.
Unit notes and reporting preferences cannot set the source currency or
scale. Configure source measures in [Operating context](OPERATING-CONTEXT.md).
A related card describes a connection. It grants no access or join rule.

## Additional calculations

| Question | Calculation |
| --- | --- |
| How many sites reported observations? | `count distinct site on observations` |
| What is the number of observations per volunteer? | `count observations / count volunteers` |
| What fraction of shifts were filled? | `count shifts where status = filled / count shifts` |
| How many samples did we collect over the past week and the week before? | `sum samples on observations last 7 days on observed compare previous` |

Distinct counts use database groups, exclude nulls and reject truncated
results or more than 1,000 groups. Group values stay out of the answer.
For a ratio between tables, select the denominator's table as the related
card. Each aggregate runs separately under current permissions, so changes
between reads can affect results. This is a ratio of totals. There is no
implicit join. A zero denominator or incompatible measures prevent a result.

Rolling windows cover 1–999 local calendar days including today. The end
is the start of tomorrow in the reporting zone. An optional comparison
uses the preceding equal number of calendar days. Rolling windows and
ratios cannot be combined in the same formula.

## What the agents receive

Each run pins the label's revision. The lead and each worker independently
match up to five published names in their own question. A catalog detail
lookup can also supply up to five definitions for each requested card.
Agents can read additional published community entries through the existing
`get_organization` tool. The section names are `community`, `community_2`
and so on, with up to 12 entries per section. Workers rebuild the list
under their own permissions. Scheduled runs resolve the owner's label
when they run. A resumed run keeps its revision and rechecks access.
For scheduled and multipart questions, the service can supply live results
for up to three matching advanced calculations. Each worker resolves its
own results. A different period or breakdown needs its own query.
The assistant treats the text as reference data. Proposals and reviewer
identities stay out of the prompt. A scheduled run uses the owner's
current context at the start of that run. A resumed run keeps its pinned
revision and rechecks access. A new run sees subsequent edits.

The service checks both ends of a related-card link and revalidates
calculation columns. Losing access or changing an incompatible source
can make a definition unavailable. The service also rechecks the author
and reviewer before publication. Teams may span labels. Team rights
alone cannot expose another label's proposal.

## HTTP and storage

For community knowledge, use GET and POST on
`/api/v1/accounts/{account_id}/agent/definitions?community=1`.
Use the same action, team and revision fields as a catalog proposal.
Supply only `category`, `name` and `meaning` in `entry`. Their limits are
50, 80 and 480 characters respectively. Omit `card_id` and `quality`.

Proposals may include `citation` (up to 280 characters), `document_id`
with `document_revision`, and a `question` containing the ID and version
of the requester's answered knowledge question. The server verifies the
references and records the actors. A GET with `history=<name>` and
`community=1` or `card_id` returns visible publications. Pass the
returned `before` value to read the next page of snapshots. A restore
uses `action` set to `restore`, the historical `version` and its
`provenance.revision` as `restore_revision`, plus both current revision
tokens.

Use `GET /api/v1/accounts/{account_id}/agent/definitions` to read the
caller's eligible items, team choices and revision tokens. Use the
`card_id` query parameter to select a visible table or column. For a
quality report, use `?quality=1` without a card. For a draft, use
`action: "suggest"` with the card and both revision tokens. For a
change, POST to the same URL with that parameter and both revision tokens
from the read. The following example uses illustrative IDs.

```json
{
  "action": "propose",
  "revision": 0,
  "access_revision": "current-access-version",
  "team": "team:operations",
  "entry": {
    "card_id": "catalog-card-id",
    "name": "Open orders",
    "meaning": "Orders still waiting to ship",
    "grain": "One customer order",
    "formula": "count orders where status = open"
  }
}
```

For subsequent actions send the item's `version` in place of `team` and
`entry`. The response lists available actions. A conflict requires a
fresh read. Checks return a preview without saving the value. The
[agent API schema](../serv/agent.openapi.json) describes the request and
response types.

Definitions use the existing append-only operating context store. The
scope includes the account and label creation event. Recreating a label
starts a new scope. A label can hold up to 256 pending and published
entries combined, with a 512 KiB limit per snapshot. Each change appends
a snapshot, including the actor. Access is enforced by the service.
Current limitations include one related card per definition and no
automatic conversion of currencies or units.

## Verification

The demo suite provisions separate accounts with matching source permissions
for two labels. An author and reviewer publish a definition. A reviewer on
the other label tries the same actions. The live lead also drafts a
private worksheet. The suite checks that a different label cannot reuse
the preview and that a pending correction stays out of agent input.
It checks model requests,
responses, and live database sums across SaaS, retail, coffee, corrugated
packaging and PCB fabrication. Run with Docker available. For the live review test, [configure an Ax selection profile](../CONFIG.md#optional-ax-decision-models) and export its key first.

```sh
go test ./serv -run '^TestKnowledge' -count=1
GJ_REVIEW_LIVE=1 GJ_REVIEW_MODEL=gpt-6-luna GJ_AGENT_SELECTION_REVIEWS=true \
  go test ./serv -run '^TestKnowledge' -count=1 -v
go test ./serv -run 'Test(CommunityReview|GuidedSetupMetadata|BusinessDefinitionLifecycle|LabelReviewAndReportScopes|OperatingLabelIsolation|VerifiedCalculations|DefinitionQualityFindings|PrivateLegacyInventory|RunContextInspector|OrganizationTypes)$' -count=1
GJ_OPERATING_DEMOS=1 go test ./cmd -run '^TestBusinessDefinitionDemos$' -count=1 -timeout 30m
GJ_OPERATING_LIVE=1 GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna \
  GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY go test ./cmd -run '^TestBusinessDefinitionDemos$' -v -count=1 -timeout 30m
GJ_OPERATING_LIVE=1 go test ./serv -run '^TestOperatingLabelIsolation$' -v -count=1
```
