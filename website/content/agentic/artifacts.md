---
title: "Artifacts Overlay"
description: "How DeepORG stores personal queries, fragments and workflows."
nav_group: "agentic"
doc_kind: "guide"
weight: 45
---

## What belongs to you

DeepORG saves reusable work in `gj_artifacts`. The server sets the owner and account from your verified session. Switching accounts changes the set of artifacts the catalog can show you. Two people can use the same name without overwriting each other.

## Saving and running a query

Running a named query never saves it automatically. To keep an operation, explicitly create a `saved_query` artifact with a name and the query text. A saved query can import a fragment from the same account and owner with `#import "./fragments/name"`. Imports cannot traverse directories or point to absolute paths.

The agent can also write a new [dynamic query](/start/saved-queries/) for every question. A saved operation gives its caller no additional access. The same source permissions, role checks and approval rules apply.

## Workflows and watches

Workflows are stored in the same database. When a watch uses a saved subscription, DeepORG checks that the subscription belongs to the owner and runs it under that person’s account. If a referenced artifact disappears, the watch cannot substitute a file from the server.

The catalog uses a bounded search index. Execution loads the full artifact from the store, even when search results include only a preview. The built-in demo also includes read-only examples packaged with the program. Those examples are isolated from your installation.
