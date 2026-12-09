---
title: "What The Environment Is"
nav_title: "Overview"
description: "Practice questions with hidden answer keys, a separate copy of the data for every try, and a score that a model cannot talk its way past. The words these pages use, explained."
nav_group: "environment"
doc_kind: "concept"
weight: 10
---

The DeepORG environment turns a company's operations into a practice world for
an AI model. The model answers questions and makes changes, and every try is
scored. You use it to train a model, or to
measure how well one does. This page explains how it works and the words the
rest of these pages use.

## Words these pages use

- **Environment**, or RL environment: a practice world where an AI model tries
  tasks and gets a score for each try, so it can learn by practice. RL stands
  for reinforcement learning, which is learning from those scores.
- **Task**: one practice question, such as "How many accounts are past due?",
  with everything needed to score the answer.
- **Episode**: one try at one task: the question, everything the model did to
  answer it, and the score.
- **Oracle**, or answer key: a hidden query, written with the task, that
  returns the right answer. The model never sees it.
- **Reward**: the score for one episode, from 0 to 1.
- **World**: one complete copy of the company: its database and settings. Every
  episode gets its own.
- **Suite**: the full set of tasks you run.
- **Split**: dividing the suite into a train side, which a model practices on,
  and an eval side, which it never sees and which you measure it with.
- **Policy**: the model being trained.
- **Trajectory**: the record of an episode, which a training tool learns from.

## The database scores the answer

An agent that answers "roughly 40 accounts are past due" in a confident tone
looks the same, to an AI model grading it, as one that answers correctly.
It is entirely distinguishable to a database.

Every task carries an oracle: a read-only query, written when the task was
made, that runs against the same world the agent is working in. The agent never
sees it. Its answer is checked against what the database actually returns, at
the moment the episode runs.

Everything else in these pages rests on that. A score is a measurement rather
than an opinion, two runs of the same suite can be compared, and a model trained
on this score cannot raise it by sounding more convincing.

{{< verified by="TestCheaterBatteryScoresZero" file="agent/eval/cheater_battery_test.go" >}}

## A right answer with no work behind it scores zero

The environment records every tool call the agent makes, so it can tell a
lucky guess from real work. A task can require that the database did the
adding up rather than the model, that a change was actually made, and that no
row outside the task changed.

An agent that gives the right number without ever running a query scores zero.

{{< verified by="TestExternalAnswerWithoutDoingTheWorkScoresZero" file="cmd/eval_external_test.go" >}}

## Worlds are isolated, resettable, and identical

Some tasks ask the agent to change data, so every episode needs a world of its
own. Each worker in the pool sets up its own copy of the project, with its own
database and its own state, and an episode borrows one for as long as it runs.
A task that adds a payment does so in a world nobody else is reading, and the
world is reset afterwards.

The pool refuses to start unless every worker holds the same data. The right
answers are worked out once per run, so a worker whose rows differed would mark
correct answers wrong, and it would look like the model got worse when the
real fault was in setup.

{{< verified by="TestPoolBootsIsolatedDemoInstancesThatAgree" file="cmd/eval_pool_test.go" >}}

Time is pinned the same way. A question about "the last 30 days" is a different
question tomorrow, so both the date the agent is told and the date the data is
built for can be frozen. Then the answer to "how many overdue invoices" stops
depending on the day you asked.

## Where to go next

**If you want to train a model**

1. [Train a model](/train/): the idea, with pictures.
2. [Run the environment](/environment/quickstart/): start the container, check
   that it is ready, and run one episode.
3. [The training guide](/environment/training/): the three steps, with the
   commands for TRL, verl and Tinker.
4. [Driving episodes](/environment/drive-modes/): the three ways to run an
   episode.
5. [Building worlds](/environment/worlds/): make new practice companies, or
   build your own into an image.

**If you want to measure a model on your own data**

1. [Use your own schema](/environment/your-own-graph/): copy the shape of a
   running server, make tasks from it, and serve them.
2. [Use your own questions](/environment/your-own-work/): turn the questions
   people asked into tests.
3. [Evaluate the agent](/agentic/evaluation/): compare a new model or prompt
   with the one you trust before you switch.
4. [The reward](/environment/reward/): what to record so two scores can be
   compared at all.

Reference for both: the [CLI](/environment/cli-reference/), the
[HTTP API](/environment/http-api/), and the
[file formats](/environment/file-formats/).
