---
title: "Roll out DeepORG in your company"
nav_title: "Roll it out"
type: guides
headline: "What a rollout takes, step by step."
description: "A step-by-step guide for whoever rolls out an AI agent across a company's data: connect the systems, set who may see what, write down what the company's words mean, check answers until people trust them, hand it over, give it recurring work, and know whether it is working."
lede: "Choosing the model is the small part of an AI rollout. Most of the work is connecting the systems, deciding who may see what, writing down what the company's words mean, checking answers until people trust them, and then giving the agent real work to do every week. Companies usually bring in forward-deployed engineers or consultants for it. This page is for whoever does that work. For each step, it shows the part of DeepORG that handles it."
actions:
  - label: "Try a demo first"
    href: "/#demos"
  - label: "Install"
    href: "/start/install/"
landing: true
toc: false
---

{{< band label="Before you start" title="Pick five questions people already ask." >}}

Start with questions a team asks every week, and whose answers someone already knows. *How many support tickets are open? Which accounts renew this month? What did we invoice last quarter?*

A known answer makes the first check cheap. When DeepORG gets one of these right, the person who knows the number can see it at a glance. When it gets one wrong, you find out on day one, not in a meeting a month later.

{{< endband >}}

{{< band label="Step 1 · Set it up" title="Install it and connect your databases." >}}

Install DeepORG and run it. A setup page opens in your browser, and you finish there:

```bash
curl -fsSL https://deeporg.io/install.sh | bash
deeporg
```

Setup has three steps. You create your admin account, paste your database's connection URL, and choose a model for the agent. DeepORG tests the connection and tells you how many tables it found. To connect another database later, open **Admin → Setup**.

{{< grid >}}

- **It finds your tables for you.** DeepORG builds a searchable map of every table, column and relationship it finds. The agent looks things up in the map and writes its own queries.
- **It reads relationships from your foreign keys.** The agent does not have to guess how two tables join.
- **One answer can use several databases.** It can use the app database and the warehouse together in one answer.
- **Nobody can write at first.** Nobody can change your data through DeepORG unless an admin allows it later. Connect with a database user that can only read, and your database makes sure of it too.

{{< endgrid >}}

[Quick start](/start/quick-start/) · [Each screen, then a server](/start/deploy/) · [Setup for each database](/guides/)

{{< endband >}}

{{< band label="Step 2 · Access" title="Decide who may see what, once." >}}

Start with the accounts you want to pilot, such as Finance and Operations. The installation admin chooses which data sources each account can use. Within those limits, an account admin makes access labels for people who need the same kind of access.

In **Admin → Setup**, an installation admin can set each table to everyone, admins only, or nobody. A data role can narrow which rows and columns a person can see. For example, a sales rep can see only rows where the owner email matches their verified sign-in. An account admin can then use that role in an access label.

{{< grid >}}

- **Identity comes from the sign-in.** It never comes from anything the person or the model types. Claude Code signs in as the person too.
- **The same rules apply everywhere.** A question from the console, from Claude Code or from a routine is checked as the person it is for.
- **Changes wait for a person.** A change the agent proposes is first tried out in a transaction that is rolled back, then held in the Inbox until someone approves that exact version.
- **Admins can remove access to one account.** A person who leaves Finance loses its work and data. They keep their login and can still use any other accounts they belong to.

{{< endgrid >}}

[Accounts and membership](/start/accounts/) · [Your rules, your approval](/why/your-rules/)

{{< endband >}}

{{< band id="terms" label="Step 3 · Your words" title="Write down what your terms mean." >}}

Every company has words that mean something specific: *active customer*, *at risk*, *shipped late*. Tell the agent once, in the console. You can say it in the chat:

> Remember that an active customer means one with a paid invoice in the last 90 days.

Or open **Memory**, type the same sentence and choose **Remember**. A memory starts as yours alone. Choose **Share with team** and the agent uses it for everyone's questions.

{{< grid >}}

- **The agent uses it on every question.** You do not have to repeat the definition each time you ask.
- **Longer instructions go in Skills.** A skill is a set of steps the agent follows when a request matches, such as how your team calculates churn.
- **The agent can suggest notes on tables.** It can draft one from a conversation, and the draft waits in **Artifacts** until a person approves it.
- **A note only adds context.** It cannot grant access or let anyone write where they could not before.

{{< endgrid >}}

[How notes work](/agentic/annotations/)

{{< endband >}}

{{< band label="Step 4 · Trust" title="Check the answers until people trust them." >}}

People trust answers they have checked, so DeepORG makes each answer quick to check.

{{< grid >}}

- **Every answer shows its queries.** **Data** opens the figures an answer came from, and **Evidence** opens what the agent looked at to get them.
- **The database does the maths.** Sums, counts and rankings run in your database, so the model does not add up rows itself.
- **People can say when it is wrong.** Each answer has a Helpful and a Wrong button. Wrong asks what it should have said, and the report is kept with the queries the agent ran.
- **Answers become tests.** A question answered with one figure the database computed can become a test. The test asks the agent again and checks its answer against what the same query returns today. Run the tests before you switch to a new model.

{{< endgrid >}}

Turning real questions into tests is done from the command line today. [Measure your agent on your own questions](/environment/your-own-work/) shows how.

[Answers with the data behind them](/why/answers-with-evidence/)

{{< endband >}}

{{< band label="Step 5 · Hand it over" title="Hand it to the people who ask." >}}

Once you have checked the first answers, open **Accounts → Account access and teams → Invite to account**. Choose an access label and a team, then send the invitation link. A teammate can use their existing login or choose a password if this is their first time on a password-based installation. The link expires after seven days. You can revoke it before they join.

{{< grid >}}

- **They ask in the console.** They type a question in plain words on the Agent page and see the queries behind each answer.
- **They can use Claude Code.** The **Connect** page shows one command. Claude Code then signs in as that person, under the same rules, with no token to copy.
- **What needs a person goes to the Inbox.** A change waiting for approval, a routine's answer and a run that stopped each land in the Inbox.

{{< endgrid >}}

Most people outside engineering work in Slack, Teams or email, and DeepORG has no app for those yet. What it has today is a webhook: a watch can post each event as JSON to an address you allow in the config, and a workflow tool such as Power Automate or Zapier can turn that into a message in the channel where the team already talks.

[Agent docs](/agentic/server-agent/) · [Watches and their delivery](/agentic/watches/)

{{< endband >}}

{{< band id="recurring" label="Step 6 · Recurring work" title="Give it a recurring job." >}}

People come to trust the agent by asking it questions. The work that makes a rollout worth paying for is the job someone does every week: chase tickets nobody answered, flag accounts that stopped using the product, check that last night's load arrived. A routine is that job, written down once. Ask for one in the chat, in plain words:

> Every weekday at 9am, find open support tickets with no reply for three days and raise each one's priority to high.

The agent sets the routine up, and it appears under **Watches**.

For a first pilot, choose a recurring report each team already checks. Ask a teammate to review the calculation, deliver the approved report in **Inbox**, and see whether recipients return for the next run.

{{< grid >}}

- **It looks before it proposes.** When the routine runs, on its schedule or when the data it watches changes, the agent looks up what the decision depends on, then says in plain words whether a change is called for.
- **A change waits for its owner.** Like any change the agent proposes, it is tried out in a transaction that is rolled back, then held. The owner gets an "action needed" notification in the Inbox and approves or rejects that exact version.
- **It checks its own work.** A change can say what it should achieve: a query and the number it should reach. DeepORG measures it before the change and again after, and records whether it got there. If it did not, the agent is asked to look into why.
- **It has a budget.** Each person and each routine has a cap on model tokens over a rolling day. A run over its cap stops, and the owner is told.

{{< endgrid >}}

[What a question left running can do](/watch/) · [How routines work](/agentic/watches/#routines-that-act)

{{< endband >}}

{{< band id="working" label="Step 7 · Measure" title="Know whether it is working." >}}

Three questions tell you whether a rollout is landing, and DeepORG keeps a record of each.

{{< grid >}}

- **Do people trust the answers?** Every Helpful and Wrong rating is kept, with the queries behind the answer and, for a wrong one, what it should have said. An admin sees everyone's.
- **Are the answers still right?** The tests made from real questions in Step 4 pass or fail against today's data. Run them every week, and before you change models.
- **Do the changes work?** DeepORG tallies how each routine's changes turned out: whether each one reached the number it was meant to.

{{< endgrid >}}

There is no single adoption report yet that puts these together with who asked and how often. For now, these three are the record. The [agent docs](/agentic/server-agent/) list the address that returns each one.

[Learning from real work](/experience/)

{{< endband >}}

{{< band id="cost" label="Cost" title="Keep the model bill down." >}}

You pay your model provider for the tokens the agent uses. Two things keep that bill down.

{{< grid >}}

- **The database does the counting.** A total over a million rows reaches the model as one number. So the size of your tables does not drive the cost.
- **You can try a cheaper model on your own questions.** The tests from Step 4 are your company's real questions, checked against your database. Run them on a cheaper model, and switch if it passes the same tests.

{{< endgrid >}}

{{< endband >}}
