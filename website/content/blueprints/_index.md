---
title: "DeepORG Blueprints"
description: "Set up reusable workflows for your bots and teammates. Follow a dispatch payment check from setup through private review and a verified result."
nav_group: "product"
doc_kind: "overview"
landing: true
toc: false
---

<div class="document-landing blueprint-walkthrough">
  <header class="document-hero">
    <div>
      <p class="dx-kicker"><a href="/product/">Product</a> / DeepORG Blueprints</p>
      <h1>Build a workflow your team can review.</h1>
    </div>
    <div>
      <p>A Blueprint defines the steps, the bots and skills involved, and what people need to review. Follow a dispatch payment check in the DeepORG console.</p>
      <div class="home-actions"><a class="button-primary" href="#dispatch-workflow">See the dispatch workflow</a><a class="button-secondary" href="#today">Try it with your data</a></div>
    </div>
  </header>

  <section id="dispatch-workflow" class="document-story document-story--flip" aria-labelledby="dispatch-workflow-title">
    <div class="dx-value-copy">
      <h2 id="dispatch-workflow-title">Set up the payment check</h2>
      <p>In <strong>My Blueprints</strong>, Maya chooses <strong>Ask Finance about payment</strong> and <strong>Report the team’s verdict</strong>. DeepORG shows the two steps for review.</p>
      <p>Maya selects Dispatch bot and its pinned skill, enters dispatch 1042, and chooses Finance. She reviews the question before sending it to the team.</p>
    </div>
    {{< product-shot name="blueprint-setup" subject="the dispatch payment check setup" alt="The dispatch check preview shows the question for Finance, the Dispatch check skill and the two workflow steps. Maya can send the question or edit it." caption="Maya reviews the question before sending it to Finance. The console uses sample dispatch and invoice records." >}}
  </section>

  <section id="finance-review" class="document-story" aria-labelledby="finance-review-title">
    <div class="dx-value-copy">
      <h2 id="finance-review-title">Review the invoice in Finance’s Inbox</h2>
      <p>Leo opens the request in <strong>Inbox</strong>, selects Finance bot and its pinned skill, and confirms the invoice belongs to dispatch 1042. He chooses <strong>Check evidence</strong> to verify the payment status, then <strong>Share result</strong> to send the verdict.</p>
    </div>
    {{< product-shot name="blueprint-finance-review" subject="Finance’s private review in Inbox" alt="Leo’s Inbox shows a confirmed payment check ready to share. The expanded private evidence lists invoice 8111, Finance bot and the Finance check skill." caption="Finance reviews the linked invoice in its own Inbox before sharing the payment verdict." >}}
  </section>

  <section id="dispatch-verdict" class="document-story document-story--flip" aria-labelledby="dispatch-verdict-title">
    <div class="dx-value-copy">
      <h2 id="dispatch-verdict-title">Recheck the verdict in Shipping’s Inbox</h2>
      <p>Maya chooses <strong>Recheck result</strong> to verify that the payment verdict is still current. Shipping receives the result for dispatch 1042. The invoice number and evidence stay private to Finance.</p>
      <p>This Blueprint reports the result so Shipping can decide what to do next.</p>
    </div>
    {{< product-shot name="blueprint-verdict" subject="the verified payment result in Shipping’s Inbox" alt="Maya’s Inbox shows the question for dispatch 1042 and confirms that Finance verified payment. The card includes a Recheck result action." caption="Shipping gets a current verdict for dispatch 1042. The dispatch stays queued." >}}
  </section>
</div>

{{< blueprint >}}

{{< band label="Building a Blueprint" title="Start with a check that works" >}}

Finance has a bot that checks how many unpaid invoices are past a chosen date. Its owner starts from a saved result, adjusts the maximum and tests the new target. DeepORG saves the method and sample checks in a private Blueprint. Finance can open it again when the next set of invoices comes due.

From a verified count in chat, open the Blueprint Agent and describe the check you want to keep. It suggests a name and target. DeepORG reruns the count so you can review the result before saving the draft.

In **My Blueprints**, you can also start with a published count or choose a task or routine that uses one. Enter a maximum or tell the Blueprint Agent what you want to flag. DeepORG checks the count with your access. The original schedule stays in place. Once you save the new report, you can run it on demand or give it a schedule of its own.

{{< endband >}}

{{< band label="Sharing inside DeepORG" title="How teams reuse the same Blueprint" >}}

Suppose the European finance team wants to use the same invoice check. Someone with publishing rights on that team can share a reviewed version in the Blueprint library. Teammates choose their own bot, use the invoices they can access and set a target that fits their customers. They preview the count before saving it.

You can also share a draft with one coworker. An account admin can publish a reviewed version for everyone in the account.

Teammates can suggest a new maximum for the count. The publisher reviews the suggestion before sharing it. When a new version is available, each teammate can compare it with their copy and keep their own target. Tasks they already saved keep using the version they reviewed.

Publishers can see who adopted each recorded version. They can compare earlier settings and publish them again for the same team. Open Running to see the checks, approval requests and verified outcomes for your own assignments.

{{< endband >}}

{{< band label="Shipping preview" title="The same checks can lead to different actions" >}}

Portland and Leeds are warehouses in the same company. Both need to know whether an order is packed and paid. Finance can confirm payment for that order while keeping the customer’s billing history private.

In DeepORG, a shipping team can share a Blueprint that asks Finance for a payment verdict. The receiving team can use a report-only workflow, or review a dispatch hold in Inbox. A workflow can also use a current payment or packing verdict to ask for approval to escalate a ticket linked to that dispatch.

DeepORG checks the record link and the team’s verdict again before each ticket change. If work stops partway through, the approval shows which steps have already committed.

{{< endband >}}

{{< band id="revenue" wide="true" label="Scheduled checks" title="When should a bot open or close a case?" >}}

You can schedule any published count you can use in a Blueprint. For example, a warehouse could check every hour for orders waiting to ship. It could open a case when the count rises above 20 and close it after two hourly checks in a row at 10 or fewer. DeepORG tells you in Inbox when the case opens and when the count recovers.

In **My Blueprints**, choose **Draft a recurring Blueprint** to describe the schedule and the changes together. The Blueprint Agent looks for a published count you can read and a bot with the right skill.

> Have the Shipping team bot use Order review to check Waiting orders every hour. If more than 20 orders are waiting, open a case. Close it after two checks in a row at 10 or fewer. For orders in the west region with status ready, raise priority from normal to high. Ask me about up to five orders a day and 30 in total for two weeks.

You can name the count, bot and skill directly. If your organization enables matching by description, you can also describe the work in your own words. When several choices fit, the agent asks you to choose.

If you need a new skill, the Blueprint Agent can write one for your primary bot. It tries the instructions on sample counts and checks that the bot would ask for approval to make the right changes within your limits. You can read the instructions and see each test result. Once the tests pass and you approve, DeepORG saves the skill in **Skills** and attaches it to your Blueprint. The skill stays private when you share the Blueprint.

For a shared bot, you can send the tested skill to the bot’s owner for approval in **Inbox**. If someone else needs to publish it, they review it next. Everyone who can use the bot can then use the new skill. You still decide what the bot may change and when monitoring starts.

If you already have a skill, choose **Test and improve an existing skill**. The agent tries it on sample counts and proposes changes only if a check fails. The skill owner can compare both versions in **Inbox** and see which checks the revision fixed. Running count assignments keep their original version.

You can change the selections and review the current count, schedule and action policy together. Saving creates a private Blueprint, a reusable policy and a 30-day schedule. You decide when to start monitoring and approve each proposed change in Inbox.

You can also let the bot ask for approval to raise the priority of a specific shipping queue. In My access, give it permission to request that change once. The count and the queue must both be in your default database. If you approve, DeepORG checks that more than 20 orders are still waiting before it changes the priority. It verifies the change and keeps checking the backlog until the case can close.

If different orders need attention each day, you can describe a reusable action policy to the Blueprint Agent. In **My Blueprints**, choose **Draft an action policy**. Try “For orders in the west region that are ready to ship, raise priority from normal to high. Allow five requests per day and 30 in total for two weeks.”

Check which orders qualify, what will change and when the permission ends. You can edit the draft before saving it in My access. You choose when to attach it to a scheduled count. Every monitor using that policy shares those limits. For a single change, the bot can act automatically only if you and your installation’s rules both allow it.

You can also put several changes in order. A support bot could raise a ticket’s priority and then mark it as escalated. Your installation needs to support both actions in that order. You review one plan per ticket in Inbox. Before each step, DeepORG checks that the backlog is still above the threshold and the ticket still qualifies. If a later step stops, earlier changes stay in place. You can see what happened in Running.

The built-in Revenue Operations monitor tracks the share of receivables that are more than a set number of days past due. You choose the age, target and schedule. It checks balances and exchange rates, excludes disputed invoices from reminders and drafts messages for eligible invoices. If you enable sending through a compatible billing connector, each reminder needs approval in Inbox. The monitor checks payment records before closing a case.

Teams can share the Revenue Operations Blueprint. Each team chooses its own data, reporting currency, schedule and reminder policy. Open Running to see when your next check will happen, which cases need attention and which payments DeepORG has verified.

The **Ticket SLA** Blueprint checks whether support tickets have missed their resolution deadlines. You choose how many overdue tickets should open a case. Your bot can draft an escalation or ask you to approve sending it through a support connector. DeepORG keeps the case open until it can verify when each tracked ticket was resolved.

{{< endband >}}

{{< band id="today" label="Available today" title="Try a Blueprint with your own data" >}}

Open **Blueprints** in the console to try the overdue invoice or open ticket report. Choose a bot with a pinned skill and a published count you can read, then preview the result. You can save a private Blueprint from a reviewed check and, if you have publishing rights, share it with your team.

Administrators can manage signed report files for offline transfers between installations.

<div class="home-actions"><a class="button-primary" href="/start/quick-start/">Set up DeepORG</a><a class="button-secondary" href="/bots/">Explore bots and skills</a></div>

{{< endband >}}
