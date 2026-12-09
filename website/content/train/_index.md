---
title: "Train a model on your own company's data"
kicker: "Train a model"
headline: "Train an AI model on your own company's data."
description: "DeepORG turns your databases into practice questions for an AI model and checks every answer against your database, so a model can learn from its own attempts. Train a smaller model you can run yourself, with Hugging Face TRL, verl or Tinker."
lede: "DeepORG turns your databases into practice questions for an AI model, and your database checks every answer the model gives. That lets a model learn from its own attempts, with nobody grading them by hand. Use it to train a smaller model that you can run yourself, with training tools your team may already use."
scene: "env"
scene_label: "Animated diagram of one practice round: the data is reset, the model gets a question and works on it, it answers, a hidden query checks the answer in the same database, and a score comes back."
scene_caption: "reset / try / the database checks it"
actions:
  - label: "See how it works"
    href: "#how"
  - label: "Read the training guide"
    href: "/environment/training/"
landing: true
toc: false
---

{{< band label="Why train a model" title="What you get from a model trained on your own work." wide="true" >}}

Most company agents run on a large model from OpenAI, Anthropic or Google. That works well, but you pay for every question, your data goes to the provider, and the model has never seen your tables before. A smaller open model that has practiced on questions about your own systems can answer many of them for far less, on servers you choose.

{{< train-figure "compare" >}}

{{< endband >}}

{{< band id="checks" label="The hard part" title="Training needs a score for every answer. Here, your database gives it." wide="true" >}}

A model learns by trying, getting a score, and changing so that it scores higher next time. The score is the hard part. It usually comes from people, which is slow and expensive, or from another AI model reading the answer, which a confident wrong answer can fool.

In DeepORG every practice question comes with a hidden answer key: a query, written when the question was made, that runs against the same data the model used. The database decides whether the answer is right, and it also checks that the model did the work, by looking at the queries it ran.

{{< train-figure "judge" >}}

So an answer that sounds right but is wrong still fails, and so does a lucky guess. The only way for a model to score higher is to look things up properly and get them right.

{{< endband >}}

{{< band id="how" label="How it works" title="One practice round, from question to score." wide="true" >}}

{{< train-figure "loop" >}}

The model does the same job DeepORG's agent does when it looks up data for your people: it searches a map of your tables, writes queries, and answers. What it learns in practice is the skill it uses at work.

{{< endband >}}

{{< band id="steps" label="The recipe" title="Training happens in three steps, in this order." wide="true" >}}

{{< train-figure "steps" >}}

The order matters because of how step 3 learns. It compares tries at the same question with each other, so it needs some of them to be right:

{{< train-figure "groups" >}}

A small model that has never seen your systems gets almost every question wrong. Steps 1 and 2 get it to the point where some tries succeed, and from there step 3 has something to learn from.

{{< endband >}}

{{< band id="questions" label="Practice questions" title="The questions can come from our demo company, your schema or your people." wide="true" >}}

Every question is checked before it is used: DeepORG runs its answer key first and drops any question whose answer it cannot work out.

{{< train-figure "sources" >}}

{{< endband >}}

{{< band id="tools" label="Training tools" title="It works with the training tools teams already use." wide="true" >}}

DeepORG provides the questions, the separate copies of the data and the scores. The training itself runs in a tool you choose, and the repository has a ready-made connection for each of these three.

{{< train-figure "tools" >}}

Other tools that learn from chat examples, such as Unsloth, Axolotl and OpenRLHF, can read the examples from step 1 as they are.

**Where your data goes.** With TRL or verl, training runs on your own machines. Tinker is a hosted service, so the practice questions and the model's answers are sent to Thinking Machines. Step 1 also sends the questions to whichever large model you choose to learn from.

**Using the trained model.** Serve it with any server that speaks the OpenAI API, such as vLLM, and point DeepORG at it. The agent uses it like any other model.

{{< endband >}}

{{< band id="today" label="What works today" title="What has been tested, and what has not yet." >}}

- **Tested:** the practice questions, the separate copy of the data for every try, the database check, and turning good tries into training examples.
- **Tested end to end:** TRL on a laptop with a tiny test model, and Tinker on its free tier. Both runs were short, to check that every part connects. They were not meant to make the model better.
- **Not yet:** a full run of verl on real GPUs, and a published score for a model trained this way. We will publish one when we have it, alongside the [public benchmark](/benchmark/).
- **What you need:** a machine with a GPU or a Tinker account, Python, and a key for a large model to learn from in step 1.

Agent runs vary from one run to the next, so compare models with several runs each, never with one.

{{< endband >}}

{{< band id="start" label="Try it" title="Start with the demo company." >}}

The demo environment runs in one container. It holds a made-up company, its data and its practice questions, and needs nothing else:

```bash
docker run -d -p 8090:8090 --tmpfs /tmp:size=1g dosco/deeporg:env-latest
```

From there, the [training guide](/environment/training/) takes you through the three steps with the commands for each tool. If the words are new, start with [what the environment is](/environment/overview/), which explains each one.

{{< endband >}}
