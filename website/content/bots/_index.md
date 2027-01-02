---
title: "How to create and share bots in DeepORG"
headline: "Which bot would you ask?"
lede: "Sam’s order is late. Pick a bot to see how its goal and instructions shape the answer."
description: "Try three example bots on the same late order. See how a goal and a pinned skill shape each answer, then learn how to make a bot and share it with your team."
nav_group: "agentic"
doc_kind: "overview"
toc: false
landing: true
---

{{< bot-demo >}}

{{< band label="Your first bot" title="How do I make a bot like Dash?" >}}

A bot is a version of the DeepORG agent you set up for a particular job. Open **Bots** and give it a name and a goal. If you already have a chat that worked well, choose **Save as bot**. DeepORG drafts instructions from your recent questions and suggests skills you used.

A **skill** is a set of instructions you can reuse. In **User → Skills**, write down how you check a late delivery or import the steps from a Markdown file. Pin that skill to Dash and DeepORG reads it every time you ask Dash a question.

You can pin up to eight skills and add up to four questions to help people start a chat. Dash can still find other skills you have access to.

[DeepORG Blueprints](/blueprints/) let you save a check that works. Try the shipping preview to see how two teams could use the same method with different permissions.

{{< endband >}}

{{< band label="In a chat" title="Can I ask another bot just once?" >}}

Yes. Suppose you picked Dash for this chat and now you want to check a charge. Start your message with Penny’s name.

> @Penny Can we refund Sam’s shipping fee?

Penny answers that question. Your next message goes back to Dash.

New chats start with your primary bot unless you choose a specialist. You can change the bot for one conversation. Your next new chat still starts with your primary bot.

Open **Bots → Capabilities** to find specialists your organization offers. Your admin can add a bot to everyone’s list or let people add it themselves. A required bot stays on your list. You choose when to use it.

When your teammates need to see the answer and ask follow-up questions, invite a bot into a [shared conversation](/conversations/).

{{< endband >}}

{{< band label="Sharing" title="Who can use my bot?" >}}

A bot you create with **New bot** starts private. To share it in a managed account, review the draft for private details and recommend it to an admin. The admin approves that version for specific accounts or for people with selected access labels. Everyone in that audience must already have access to the pinned skills.

**Each person uses their own data access.** If you share Dash with a teammate, Dash can only look up orders that teammate can see.

When memory is on, Dash starts with its own private notes for you. Other people who use Dash have their own notes.

Open **Bots → Details** to let Dash read selected personal memories, such as your time zone, or all your personal memories. Dash saves new notes for itself. Its routines can use those notes. Only ordinary web chats can use the personal memories you share. You can also turn memory off for Dash without deleting your notes.

{{< endband >}}

{{< band label="Updates" title="What happens when I change a shared bot?" >}}

Your changes go into a private draft. Your team keeps using the published version until an admin approves the update. If you edit a draft while it’s under review, you’ll need to submit it again.

You can save up to five test questions and compare the draft’s answers with the published bot’s. Both start without chat history or personal memory. For Dash, try asking about a package that made the last truck and one that missed it.

<div class="home-actions"><a class="button-primary" href="/start/quick-start/">Set up DeepORG</a><a class="button-secondary" href="/agentic/lead-agent/">Read the agent guide</a></div>

{{< endband >}}
