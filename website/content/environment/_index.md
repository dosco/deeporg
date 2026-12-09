---
title: "The DeepORG Agent Environment"
description: "Practice questions about a company's data, a separate copy of the data for every try, and a score from the database. Use it to train an AI model or to measure one."
nav_group: "environment"
weight: 5
---

The environment is a place for an AI model to practice working with a
company's data. It holds a set of practice questions, gives every try its own
copy of the data, and scores each answer by checking it against the database.
Nobody grades the answers by hand, and no other AI model is asked for its
opinion, so a confident wrong answer scores zero.

You can use it two ways: to train a model, or to measure how well a model does.
It runs as a container that starts with a demo company already inside, or as the
`deeporg` command pointed at your own schema.

<div class="agentic-path-grid">
  <article>
    <span>Train</span>
    <h2>You want to train a model on company data.</h2>
    <p>Start the demo container, then follow three steps: learn from a strong model, keep your own best tries, and practice with scores. It works with Hugging Face TRL, verl and Tinker.</p>
    <a href="/train/">How training works</a> · <a href="/environment/training/">The training guide</a>
  </article>
  <article>
    <span>Measure</span>
    <h2>You want to know how a model does on your data.</h2>
    <p>Copy the shape of your own schema into a local practice world filled with made-up rows, or turn the questions your people already asked into tests. Then run any model against them.</p>
    <a href="/environment/your-own-graph/">Use your own schema</a> · <a href="/environment/your-own-work/">Use your own questions</a>
  </article>
</div>

New to this? [What the environment is](/environment/overview/) explains each
part and the words these pages use.
