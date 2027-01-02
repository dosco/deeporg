---
title: "DeepORG Blueprints"
description: "Explore how companies could share teams of bots, goals, skills and tests across DeepORG installations. Try a shipping example with different local permissions."
nav_group: "why"
doc_kind: "overview"
landing: true
toc: false
---

{{< blueprint >}}

{{< band label="Inside a Blueprint" title="How would two bots get an order out the door?" >}}

The warehouse wants every paid order on the truck before the afternoon cutoff. Two bots would share that goal. Each would have a different job.

**Penny works in Finance.** A skill teaches Penny to match an order to its invoice. Two records can have the same number and belong to different customers. When the link is missing, Penny asks for it.

**Dash works in Shipping.** Dash checks that the order is packed and asks Penny whether it’s paid. The two bots follow a simple rule for that handoff. Penny can confirm payment for this order without sending the customer’s billing history.

**The warehouse lead approves the release.** At 4:15, the carrier still hasn’t scanned the package. Dash keeps the task open and alerts the lead. The pickup scan is what proves the order left.

{{< endband >}}

{{< band label="Across installations" title="What would travel from Portland to Leeds?" >}}

Imagine a distributor in Leeds wants to use the Portland warehouse’s Blueprint. The companies run separate installations of DeepORG.

**Portland would share a version of the Blueprint.** It would include the bots’ roles, skills, handoff rules, goals and sample cases. One test would give Penny an unrelated paid invoice with a matching number. If Dash says the order can ship, the test fails.

**Leeds would connect its own systems.** DeepORG would suggest where to find orders, who could confirm payment and which actions would need approval. The team could correct those choices and run the examples before assigning any work.

Portland’s live orders, private conversations, credentials and permissions would stay in Portland. Leeds could let Dash report that an order is ready while keeping the release in human hands. A later update that asks for more access would need another local decision.

{{< endband >}}

{{< band id="revenue" wide="true" label="Scheduled checks" title="When should a bot open or close a case?" >}}

You can schedule any published count you can use in a Blueprint. For example, a warehouse could check every hour for orders waiting to ship. It could open a case when the count rises above 20 and close it after two hourly checks in a row at 10 or fewer. DeepORG tells you in Inbox when the case opens and when the count recovers.

In **My Blueprints**, choose **Draft a recurring Blueprint** to describe the schedule and the changes together. The Blueprint Agent looks for a published count you can read and a bot with the right skill.

> Have the Shipping team bot use Order review to check Waiting orders every hour. If more than 20 orders are waiting, open a case. Close it after two checks in a row at 10 or fewer. For orders in the west region with status ready, raise priority from normal to high. Ask me about up to five orders a day and 30 in total for two weeks.

You can name the count, bot and skill directly. If your organization enables matching by description, you can also describe the work in your own words. When several choices fit, the agent asks you to choose.

You can change the selections and review the current count, schedule and action policy together. Saving creates a private Blueprint, a reusable policy and a 30-day schedule. You decide when to start monitoring and approve each proposed change in Inbox.

{{< endband >}}

{{< band wide="true" label="Revenue operations" title="A Blueprint could cover a whole business function." >}}

Suppose a company wants to keep the share of receivables more than 30 days overdue below 5%. A single Blueprint could give three bots responsibility for that goal.

{{< grid >}}

- **Billing measures the problem.** Every morning it divides the overdue balance by all outstanding receivables. It flags missing exchange rates before reporting a percentage.
- **Account managers investigate.** Their bot checks for disputed invoices and open support cases. It asks the account owner when the reason for a delay is unclear.
- **Collections follows through.** Its bot drafts reminders for approval, skips disputed bills and checks whether payments arrive. The team can see whether the overdue share falls.

{{< endgrid >}}

Another company could adopt those roles and tests, choose its own target and require a manager to review every customer message.

{{< endband >}}

{{< band label="Blueprint Exchange" title="How would teams find and improve Blueprints?" >}}

We’re exploring a Blueprint Exchange where teams could publish versions, explain which systems and permissions each one needs, and share the tests it passed.

A team could start with a published version, adapt it privately and share an improvement. If Leeds found a better way to handle partial payments, Portland could review the new rule, try it on sample orders and decide whether to adopt it.

{{< endband >}}

{{< band id="today" label="Available today" title="What can I try now?" >}}

**Blueprints are a design preview.** Sharing a complete Blueprint between installations and the Blueprint Exchange are planned features.

You can already [create a bot and give it a skill](/bots/), [schedule a recurring check](/watch/) and [ask a teammate for a decision](/why/human-in-the-loop/). Try writing a skill that explains how your team matches an invoice to an order. Give the bot a sample order with a missing link and see what it asks you.

<div class="home-actions"><a class="button-primary" href="/bots/">Try the bot examples</a><a class="button-secondary" href="/start/quick-start/">Set up DeepORG</a></div>

{{< endband >}}
