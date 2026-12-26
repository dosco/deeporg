---
title: "Mission Control"
description: "Review declared task trails, unseen watch events, and annotation drafts from the same map used by DeepORG agents."
nav_group: "agentic"
doc_kind: "guide"
weight: 48
---

Sign in and select an account in the console. Open `/mission` to see the tasks, watch events and drafts you can access in that account. To see another account’s work, use the account switcher. The server checks your membership and permissions on each request.

## Follow declared work

The Tasks view lists open, verifying, closed, verified, and failed tasks. Open a
task to inspect its newest-first immutable trail:

- caller journal entries;
- embedded-agent runs and their trace IDs;
- linked-watch creation;
- verification entries, including the declared expectation and observed
  saved-query result.

Task changes remain in [Agent chat](/agentic/server-agent/) for v1. Continue a
task from its drawer to pin the `task_id` above the composer. Every later chat
request sends that ID, warm-starts from the owner-scoped goal and recent trail,
and journals the run under the task. The ID remains correlation only and never
grants access or satisfies an evidence guard.

When you ask a team for a decision, the task history records when you
sent the question, when the team answered and whether DeepORG finished.
Open the link to see the result in chat. You still decide when to close
the task.

## Review the watch inbox

The Watch Inbox joins unseen events to their watch names, shows delivery status,
and exposes the bounded event payload, receipt, enrichment, and evidence in a
drawer. Marking an event seen uses the ordinary owner-scoped
`gj_watch_event(update: { seen: true })` mutation.

The watch list below the inbox shows lifecycle status, consecutive failures,
last fire time, and any linked task. Watch creation and editing remain in Agent
chat and GraphQL for v1.

## Publish reviewed graph memory

The Annotations view is the review queue for owner-only `observed` notes. Before
approval, Mission Control quotes the complete note and explains that publishing
makes it visible to agents in the account. DeepORG stamps the real approving
caller and approval time server-side.

Approved notes stay visible with their author, approver, target address, and
source task. Admins can demote a note back to `observed`. Annotation content
remains untrusted organizational data: approval cannot grant access, create
catalog evidence, or override source metadata.

## Act on agent notices

The Agent page renders every response notice instead of dropping it:

- `watch_events_unseen` opens the watch inbox;
- `task_open_unlinked` offers task-pin actions;
- `task_context_loaded` confirms the retained goal and trail count;
- `task_verify_failed` opens the failed task trail;
- `annotations_unshared` opens the annotation review queue.

Unknown future notice kinds still appear as generic notice cards, so new
server-side reminders do not silently disappear from the console.

Tasks, watches, and artifacts are queried independently. If one feature is
disabled, Mission Control hides only that tab and explains the missing
capability; the remaining views continue to work.
