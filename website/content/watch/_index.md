---
title: "Watches and Routines"
nav_title: "Watches and Routines"
description: "Schedule checks against live data. Follow a ticket deadline check from setup to a real Inbox alert in the DeepORG console."
nav_group: "product"
doc_kind: "overview"
weight: 46
toc: false
landing: true
---

<div class="document-landing watch-walkthrough">
  <header class="document-hero">
    <div>
      <p class="dx-kicker"><a href="/product/">Product</a> / Watches and routines</p>
      <h1>Keep checking after you close the console.</h1>
    </div>
    <div>
      <p>DeepORG checks your data on a schedule and tells you when something needs attention. Follow a support ticket check from setup to an Inbox alert.</p>
      <div class="home-actions"><a class="button-primary" href="#scheduled-ticket-check">See the scheduled check</a><a class="button-secondary" href="/agentic/watches/">Read the watch guide</a></div>
    </div>
  </header>

  <section id="scheduled-ticket-check" class="document-story document-story--flip" aria-labelledby="ticket-check-title">
    <div class="dx-value-copy">
      <h2 id="ticket-check-title">Choose what to check and when</h2>
      <p>Maya opens <strong>Ticket SLA</strong> in <strong>Blueprints</strong>. She selects Support bot and its pinned <strong>SLA review</strong> skill, then chooses the support ticket table.</p>
      <p>She sets the monitor to open a case at two overdue, unresolved tickets. This sample uses a one-minute watch in UTC. <strong>Drafts only</strong> keeps any escalation draft private.</p>
    </div>
    {{< product-shot name="watch-ticket-setup" subject="the ticket deadline monitor setup" alt="The console shows the support ticket table, a threshold of two breached tickets, the selected Ticket deadline check schedule and the Drafts only policy." caption="The watch supplies the schedule. The Ticket SLA monitor decides when the count needs attention." >}}
  </section>

  <section id="ticket-check-reading" class="document-story" aria-labelledby="ticket-reading-title">
    <div class="dx-value-copy">
      <h2 id="ticket-reading-title">Review the first reading</h2>
      <p><strong>Review calculation and policy</strong> previews the current count and the rule. Maya chooses <strong>Start monitoring</strong> to run the first check and see when the watch will check again.</p>
      <p>One of the two unresolved tickets is past its deadline. The count is below the threshold, so Inbox stays quiet.</p>
    </div>
    {{< product-shot name="watch-ticket-reading" subject="the first reading and next scheduled check" alt="Ticket SLA is monitoring ticket deadlines. The card shows the next check, one breached ticket out of two unresolved, and zero open cases." caption="The first reading is below the threshold. The console shows the next scheduled check." >}}
  </section>

  <section id="ticket-check-alert" class="document-story document-story--flip" aria-labelledby="ticket-alert-title">
    <div class="dx-value-copy">
      <h2 id="ticket-alert-title">Get an alert when the case opens</h2>
      <p>The second ticket reaches its deadline. On its next scheduled run, DeepORG reads the ticket table again, finds two overdue tickets and opens a case.</p>
      <p>The <strong>Ticket SLA</strong> alert appears in Maya’s <strong>Inbox</strong>. She chooses <strong>Open</strong> to see the case and how many tickets are awaiting resolution under <strong>Blueprints → Running</strong>.</p>
    </div>
    {{< product-shot name="watch-ticket-alert" subject="the Ticket SLA alert in Inbox" alt="Inbox has one new notification titled Ticket SLA. It points to an open case in Blueprints, with an Open button." caption="The scheduled check opened a case and notified Maya in Inbox." >}}
  </section>
</div>

{{< watch-landing >}}
