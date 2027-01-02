---
title: "Bots and Skills"
description: "Set up a specialist, pin reusable instructions and ask it a question. Follow a coffee lot release review in the DeepORG console."
nav_group: "product"
doc_kind: "overview"
toc: false
landing: true
---

<div class="document-landing bot-walkthrough">
  <header class="document-hero">
    <div>
      <p class="dx-kicker"><a href="/product/">Product</a> / Bots and skills</p>
      <h1>Give a bot a job and a way to do it.</h1>
    </div>
    <div>
      <p>Give a specialist a goal and pin the instructions it should use in every conversation. Follow Roastery Quality as it decides whether a coffee lot is ready for release.</p>
      <div class="home-actions"><a class="button-primary" href="#lot-release-skill">See the console walkthrough</a><a class="button-secondary" href="#compare-bots">Compare three bots</a></div>
    </div>
  </header>

  <section id="lot-release-skill" class="document-story document-story--flip" aria-labelledby="lot-skill-title">
    <div class="dx-value-copy">
      <h2 id="lot-skill-title">Save the release checklist as a skill</h2>
      <p>In <strong>Skills</strong>, Maya creates <strong>Lot release review</strong>. It tells the bot to look up the exact lot and check the recorded moisture and cupping results. Both must pass before the lot can be released.</p>
      <p>The skill also sets the reply format so Maya gets a decision, the evidence and a next step.</p>
    </div>
    {{< product-shot name="bot-lot-release-skill" subject="the Lot release review skill editor" alt="The Skills form contains the Lot release review name and instructions for checking moisture and cupping, with an Add skill button." caption="Maya saves the roastery’s release checklist as reusable instructions." >}}
  </section>

  <section id="roastery-quality-bot" class="document-story" aria-labelledby="roastery-bot-title">
    <div class="dx-value-copy">
      <h2 id="roastery-bot-title">Create a bot and pin the skill</h2>
      <p>In <strong>Bots → New bot</strong>, Maya names the specialist <strong>Roastery Quality</strong> and gives it a goal. Under <strong>Pinned skills</strong>, she selects <strong>Lot release review</strong> and saves the bot.</p>
      <p>She also adds a conversation starter for lot 184. In <strong>Details</strong>, she can see the saved goal, skill and starter together.</p>
    </div>
    {{< product-shot name="bot-roastery-quality" subject="the saved Roastery Quality bot and pinned skill" alt="The Roastery Quality details show the bot goal, Lot release review under Pinned skills, the question Can we release LOT-184?, and Start chat." caption="The saved bot shows its goal, pinned skill and conversation starter together." >}}
  </section>

  <section id="lot-release-conversation" class="document-story document-story--flip" aria-labelledby="lot-conversation-title">
    <div class="dx-value-copy">
      <h2 id="lot-conversation-title">Ask the bot for a release decision</h2>
      <p>Maya selects <strong>Start chat</strong> and asks, “Can we release LOT-184?” Roastery Quality checks the sample records. Moisture passed at 10.8%, and cupping is still pending.</p>
      <p>The bot recommends holding the lot until cupping passes. Maya gets the reason and can ask a follow-up in the same conversation.</p>
    </div>
    {{< product-shot name="bot-lot-release-conversation" subject="the release decision in a Roastery Quality conversation" alt="Maya asks whether lot 184 can be released. Roastery Quality recommends holding the lot and cites the moisture reading and pending cupping. The This turn badge names Lot release review." caption="The live reply shows the decision, evidence and next step. The This turn badge identifies the skill used." >}}
  </section>
</div>

<section id="compare-bots" aria-labelledby="compare-bots-title">
  <header class="why-hero bot-intro">
    <p class="dx-kicker">Illustrative comparison</p>
    <h2 id="compare-bots-title">Which bot would you ask?</h2>
    <p class="why-lede">Sam’s order is late. Pick a bot to see how its goal and instructions shape the answer.</p>
  </header>

  {{< bot-demo >}}
</section>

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
