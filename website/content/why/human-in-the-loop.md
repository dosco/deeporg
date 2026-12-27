---
title: "Human in the loop"
headline: "DeepORG can finish the work once your team decides."
description: "See how DeepORG asks your team for a decision and checks who can see data, review work and continue in the background."
lede: "Ask the people who know the work. When they answer, DeepORG can pick up where it paused. Account permissions govern what each person and their agent can see and change."
aliases: ["/human-in-the-loop/"]
actions:
  - label: "Read the comic"
    href: "#mrr-comic"
  - label: "See who can access what"
    href: "#access-comic"
landing: true
toc: false
---

{{< mrr-comic >}}

{{< access-comic >}}

{{< band label="What you share" title="Finance sees the question you send." >}}

The billing workflow sorts the invoices and saves the result privately. Before it goes any further, you see a draft in your Inbox.

> How should we handle failed invoices after three or more attempts in this batch?

Check the team and the choices, then send the question or dismiss it. Finance gets the question and the choices. The invoice numbers, the underlying records and the rest of your chat stay private. If Finance needs more context, you decide what to share.

{{< human-review >}}

{{< endband >}}

{{< band label="Who decides" title="Someone who knows the work can answer." >}}

An account admin can choose reviewers for each team. You can also [set up review groups from your sign-in provider](/agentic/server-agent/#set-up-human-reviews). For a question you ask in chat, DeepORG can suggest a team based on the subject, the workflows it maintains and earlier questions it answered for you. You choose where to send it. The billing workflow already names Finance.

A Finance reviewer can claim the question, ask for context or pass it to another eligible reviewer. They can ask DeepORG to compare the choices using the data they’re allowed to see. Their notes stay private. They pick the answer and confirm it.

{{< endband >}}

{{< band label="What happens next" title="You can close the laptop while you wait." >}}

After sending the question, you can give DeepORG permission to finish this request once in the background, if your organization allows it. It checks your account membership again before continuing. You can ask a teammate in the selected account for the decision. You can also open chat or Inbox to pick up the work.

For the invoice list, DeepORG runs the next step with the saved batch and Finance’s answer. You can see a receipt for each step in chat. If either script changed while you waited, DeepORG stops. Even if the same answer arrives twice, the step runs only once.

[See how to set up a workflow that pauses for review.](/agentic/server-agent/#workflow-checkpoints)

{{< endband >}}

{{< band label="Other decisions" title="The same Inbox works across the organization." >}}

**Support** can choose whether the escalation list should put the most severe tickets first or start with the nearest deadlines. DeepORG can show the reviewer both lists and use the chosen order to prepare a fresh report.

**Operations** can settle a question that comes up during a morning routine. The watch keeps monitoring while the routine waits. When the work belongs to a task, the task shows the review status and stays open for verification.

[Follow a task or routine through review.](/agentic/lead-agent/#when-a-task-or-routine-needs-a-decision)

{{< endband >}}

{{< band label="Decision memory" title="How a recurring question becomes a team rule" >}}

Three people ask Finance whether past-due subscriptions count toward monthly recurring revenue. Finance chooses “Only active subscriptions” each time. Each person can keep the answer in their own chat or share the question, choices and answer for review.

If all three share the same question and choices, a Finance expert can see how often each answer came up. If the answers differ, DeepORG shows the split and stops there.

The expert can ask DeepORG to draft a note and flag a possible exception, such as a subscription in a grace period. They can then check the proposed rule against the shared decisions and see what the calculation returns with today’s data.

Once an expert endorses and publishes the calculation, teammates can ask “What’s our monthly recurring revenue?” and get a fresh total using the Finance definition.

[See how to review a proposed rule.](/agentic/lead-agent/#how-to-review-a-proposed-rule)

{{< endband >}}

{{< band label="Across teams" title="How teams agree on a shared calculation" >}}

Suppose someone in Support asks “What’s our monthly recurring revenue?” Finance and Sales both count active subscriptions. DeepORG checks that their published calculations use the same data and filters. Two different formulas can give the same total today and disagree tomorrow.

An expert from each team checks the calculation and endorses it. One of them then publishes it for the organization. Support gets a fresh answer using the data they can see. Anyone with a personal or team definition keeps it.

If Sales changes its calculation, DeepORG stops using the shared default until both teams agree again.

[See how teams review a shared calculation.](/agentic/lead-agent/#how-to-publish-an-organization-default)

{{< endband >}}

{{< band label="Recurring work" title="What happens when a calculation changes?" >}}

You choose Finance’s definition of monthly recurring revenue for your weekly report. Each Monday, DeepORG runs the calculation again. New subscriptions change the total, and the report appears in your chat as usual.

Then Finance starts counting past-due subscriptions. DeepORG pauses the report and shows you the new calculation in Inbox. You can check it and use it for the next report, pick another published definition or remove the link. You get one request for that report even if another Monday passes.

[See how to choose a calculation for a task or routine.](/agentic/lead-agent/#choose-a-calculation-for-a-task-or-routine)

{{< endband >}}

{{< band label="Limits" title="A decision applies to one request." >}}

Choosing “Hold for Finance” changes the recommendation for this batch. It doesn’t charge anyone, contact a customer or change the rule for the next batch. A proposed change to your data goes through [your normal approval rules](/why/your-rules/).

For a workflow like this one, an expert can publish guidance for the next reviewer. A person still has to choose what happens to each batch.

{{< endband >}}
