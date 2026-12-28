# Sharing a conversation with a teammate

See the [interactive walkthrough](../../website/content/agentic/sharing.md) for a first example.

Choose **Share** in a saved web chat. Enter a teammate’s local email or membership ID, select the last reply you want to include and choose **Check access**. Only you see this check. It shows the last reply they can read under their own permissions, the reason for the first restriction and which sources each verified reply used. Later answers may repeat a restricted fact even if they ran no new query.

For example, Casey can read the first three replies about bookings. The fourth uses a commission amount Casey can’t see. The fifth includes a recommendation based on that amount. You can choose among three ways to share.

| Choice | What Casey receives |
| --- | --- |
| Share through reply 3 | The first three questions and answers. This is the default. |
| Add a summary | The same three exchanges followed by your reviewed summary, such as “Hold the discount until Finance signs off.” |
| Explicitly include the remaining replies | The five questions and answers, including any commission amounts in their text. |

If the first reply is restricted, you can share a summary alone or approve the entire selected text when policy allows. Neither option is preselected. If every reply is within their access, you can preview and share the selected text normally.

**Preview as recipient** shows the exact plain text. Check your own questions for sensitive details. A summary or an exception requires a separate confirmation for this person. The recipient gets an Inbox invitation and must sign in. You can copy their personal link. Sharing never grants access to a database or permits follow-up queries in the sender’s context.

Later replies stay private. **Share latest replies** checks the longer conversation for that person. Replacing a share keeps their link. Other recipients keep their own limits. **Remove access** invalidates the link. Removing a person from the account also closes their link and takes it out of **People with a link**. Their original share remains in **Sharing history**, which shows the latest 100 changes. If they join the account again, a fresh share creates a new link using their current access.

## Writing a summary

You can write your own text. **Draft with AI** asks for the next steps, who needs to act, and what must wait. The model should omit the reason for a hold, even when the reason is part of an approval request. The [writer](../../agent/share_summary.go) receives the selected restricted questions and answers, the access differences and your editing instructions. **Revise with AI** includes your current draft.

One review call checks what the recipient could learn from the visible messages and the proposed summary, then checks the authorized work against the withheld messages and access differences. After a grounded privacy veto, the reviewer receives the excluded wording and reason so it can check the repair without asking the writer to restore private details. Drafting and review use the lead agent's model configuration, including its provider and credentials. An unset lead model inherits the regular agent model when the provider is the same. The calls have no tools and receive no raw response objects, traces or separate recipient identifier. [Combined reviewer](../../agent/share_review_combined.go)

The [server](../../serv/thread_share_summary.go) checks for obvious links and email addresses before review. If the reviewer rejects a draft, it tells the writer which words reveal something or which instruction is wrong or missing. It explains why and lists the useful steps, conditions and limits to keep. These notes can reveal the private answer themselves. The service keeps them out of the thread, usage records and browser.

A successful first pass uses one writer call and one review call. The draft endpoint uses the normal agent HTTP deadline so a slow review has time to return. The writer gets one chance to rebuild the handoff from the notes and restricted messages. The server requires inference findings to quote wording in the candidate. It blocks a replacement that repeats any of those phrases, ignoring case and punctuation between words. A replacement must pass the checks again. Missing or contradictory feedback, a failed call or a second rejection leaves the sender without an AI draft. The calls share a deadline, rate limits and budget. If the check fails or either portion exceeds 64 KiB of encoded text, you can still write your own summary of up to 6,000 bytes.

**You decide what to share.** At preview and confirmation the [server](../../serv/thread_summary_literals.go) also checks manually edited summaries for copied private email addresses, URLs, currency amounts, long numbers and references such as AB-123. These pattern checks have limited coverage. They cannot detect arbitrary paraphrases or deductions. A human edit does not run the model checks.

Generating a draft never publishes it. The creator has to approve the exact summary alongside the readable messages for a specific person. For sources that must never be summarized outside normal access, configure `threads.no_disclosure`. See the [live model evaluation](thread-summary-evaluation.md), [review feedback results](thread-summary-feedback.md), [independent inference results](thread-summary-separate-check.md) and [results with privacy exclusion notes](thread-summary-exclusion-review.md).

## What can be shared

- Sharing requires persistent threads, a versioned installation configuration, account membership and a fixed data role. It uses the existing thread read and update permissions for the creator and read permissions for the recipient. The invitation grants no data privileges. Each link requires sign-in as the invited membership in the same account.
- The [compiler check](../../core/shared_read.go) accepts database reads with unrestricted rows or a proven account filter for that account. It verifies canonical source, schema, table, column and function permissions against the current account ceiling, label and compiled role rules. A reader with an account filter needs an explicit exception to see text based on an unrestricted result. A shared role alone cannot establish that two people see the same rows.
- Publication checks for base tables on SQLite, PostgreSQL, MySQL and MariaDB. Views, PostgreSQL tables with native row security, owner filters, custom predicates, session-dependent access, opaque operations, mutations and unverified sources are ineligible. Other systems enforcing access outside the compiler must keep the loaded schema and configuration current. Reads do not probe upstream databases for out-of-band changes.
- Only ordinary web chats with complete [execution audits](thread-execution-audit.md) are eligible. Missing, incompatible, truncated or failed runs block the entire requested prefix. This includes earlier runs without scope or input evidence. A reply with zero new queries still inherits earlier requirements. Private inputs such as memories, skills, reviews, tasks, notifications and service work prevent sharing. An automatic skill or memory lookup that verifiably returned an empty list contributes no private document.
- A share contains plain question and answer text. Titles, rich responses, run details, audits, actions and the ability to continue the chat stay private. The creator reviews any details they typed or that appear in free text. The server does not classify or redact that text. Revocation controls subsequent reads and cannot recall text someone already received.

## How the checks work

The [owner handler](../../serv/thread_shares_http.go) resolves the teammate to a current membership. The [access check](../../serv/thread_disclosure.go) reads the ordered transcript and settled runs together, checks their history references and tests each reply under both identities. A source, table, column or read rule can explain a difference. The normal share ends just before the first difference, including the question that prompted that reply in the restricted portion.

Only the creator can approve a difference in the recipient’s access. They must still have all required access themselves. Incomplete evidence, private context, unsupported operations and unverified owner access block both exceptions and AI drafting. You can still choose an earlier verified reply. The installation setting `threads.no_disclosure` can forbid exceptions for a source or a canonical `source.table` across schemas. A protected dependency anywhere in the selected range blocks both forms of exception. Use `["*"]` to allow only normal sharing. The default is `[]`.

The [storage code](../../serv/thread_shares.go) combines requirements by source, schema, table and read scope. Aliases do not change which tables are checked. Cached reads count. The installation store holds one versioned row for the thread, with up to 12 recipients, a set of dependencies for each active cutoff, and a separate exception and approved summary when applicable for each recipient. There is no transcript copy. Sharing history keeps timestamps, subject, recipient, scope, policy and fingerprints, without withdrawn summary text. Deleting the thread removes the share record.

The server rechecks the preview at confirmation. A fingerprint binds the thread instance, owner, account, membership, policy revision, audience version, selected text, mode and exact summary. An active run or a stale preview requires a fresh check. Access analysis reads up to 16 MiB of audit records and previews up to 4 MiB of text with per-message overhead. The combined encoded requirements for active cutoffs are limited to 128 KiB. An ordinary extension reuses compatible dependencies and reads audits only beyond the nearest cutoff. Private turns do no sharing work.

Each page verifies the current grant, original parent, both memberships and the creator’s full data access. The recipient must retain access to every normal reply. An exception covers only the approved remainder and is tied to that account policy revision. Even an unrelated account policy edit requires fresh approval. A changed installation configuration invalidates previous editions and can prevent re-sharing historical replies whose audit records no longer match. The reader sees a generic unavailable message when a check fails.

The sender list uses the same permission checks as opening a link. A link that needs review stays removable but cannot be copied. A retired membership is omitted from the list.

The server fetches at most 50 messages and verifies the page fingerprint against the exact preview for every mode. Single-page ordinary shares reuse the transcript fingerprint. Older multi-page ordinary shares without page fingerprints need a new preview. The reader receives a summary only on the last page. It rechecks access and the share version after buffering the result. Opening never scans the thread’s run history. The [owner’s GraphQL roots](../../serv/threads_graphql.go) keep their original access rules.

## HTTP API

Use `/api/v1/accounts/{account}/agent/shares?thread={thread}`. Account and membership IDs are decimal strings. `through` and `readable_through` are assistant message sequence numbers. For example, reply 3 ends at sequence 6.

| Request | Result |
| --- | --- |
| Owner `GET` | Current `version`, recipients, cutoffs, modes, review flags and change history |
| `POST` with `action: "analyze"`, `version`, `recipient` and `through` | `member`, `readable_through`, per-reply `steps`, `can_release`, any `stop` reason and an `analysis` token when eligible |
| `POST` with `action: "draft"`, the same scope, `member`, `analysis` and optional `summary` and `instruction` | Editable draft |
| `POST` with `action: "preview"`, the same scope and `mode` | Exact `messages`, optional `summary` and a `preview` token |
| `POST` with `action: "share"`, the matching preview fields and `preview` | A personal link, cutoff and Inbox notification |
| `POST` with `action: "revoke"`, `version` and `grant` | Revocation confirmation |
| Recipient `GET` with `&grant={grant}` | First page, `version` and visible transcript `through`, which is zero for summary only |
| Recipient `GET` with `&grant={grant}&after={last_seq}&version={version}` | Next page within the same version |

For `prefix` (the default), set `through` to the readable cutoff or an earlier reply. For `full` or `summary`, keep the selected cutoff, echo `analysis`, and send `approved: true` on confirmation. Send the same summary text on preview and confirmation. Changes use JSON. A stale update returns 409, an unsupported share returns 422 and an unavailable link returns 404. Responses use `Cache-Control: private, no-store`.

## Benchmarks

These historical measurements predate summaries, explicit approvals and page checks on ordinary shares. They exclude access analysis and drafting.

Median server time per first page on an Apple M1 Pro with Go 1.27.4 and SQLite, ten samples per case. One turn is one question and answer. Each turn uses an aliased query against `orders` with one projected column and one filter column. The fixture has one recipient, one source, one table and a fixed data role. The active checks included the account middleware, label and access policy, current configuration revision, storage reads and JSON encoding. The harness starts with verified identities and excludes login, network, model calls, share creation and browser rendering.

| Turns | Owner console | Owner text control | Shared text | Extra time over text control |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 867.2 µs | 329.4 µs | 572.1 µs | 242.7 µs |
| 10 | 1,262.1 µs | 345.9 µs | 574.9 µs | 229.0 µs |
| 25 | 1,907.5 µs | 369.2 µs | 599.6 µs | 230.4 µs |
| 100 | 1,918.7 µs | 369.4 µs | 601.8 µs | 232.4 µs |

The normal console fetches the latest 50 messages with thread metadata and rich responses through GraphQL. The shared reader starts with the first 50 approved messages. The test-only owner text control fetches that same page with the same projected fields and response size. At 100 turns the sharing checks add about 0.23 ms and 33 KiB of allocations over that control. The actual shared response is 2,808 bytes compared with 16,455 bytes for the owner console. Increasing history from 25 to 100 turns has little effect once the page is full. More distinct dependencies or a remote installation database can change these costs.

Run the [HTTP benchmark and access tests](../../serv/thread_shares_test.go) from the repository root.

```sh
go test ./serv -run '^$' -bench '^BenchmarkThreadOpen$' -benchmem -benchtime=250ms -count=10 > /tmp/thread-open.txt
benchstat -col /open /tmp/thread-open.txt
go test -race ./core ./serv -run '^TestShared' -count=1
```
