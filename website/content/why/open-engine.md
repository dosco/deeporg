---
title: "An open engine underneath"
headline: "The engine underneath is open source, and works on its own."
description: "DeepORG runs queries through an open source Go compiler available under Apache 2.0."
lede: "DeepORG compiles a request into a database query and applies your access rules. You can also embed the compiler in your own Go service under Apache 2.0."
scene: "engine"
scene_label: "Animated diagram: a nested GraphQL query on the left is compiled into one SQL statement on the right."
scene_caption: "graphql in / one statement out"
actions:
  - label: "Read the compiler docs"
    href: "/core/compiler/"
  - label: "GitHub"
    href: "https://github.com/dosco/deeporg"
landing: true
toc: false
---

{{< band id="how" label="How it works" title="One compiler for every system and every client." >}}

Point DeepORG at databases, object storage, source trees and remote APIs. The engine underneath is a compiler, not a resolver framework. It reads the live schema, plans the work and produces one optimized database query. It applies your access rules, and it serves AI assistants, REST clients and federated routers from the same engine. There is no N+1 problem and no resolver code to write, and the documented examples run as tests.

{{< svg "compiler-flow" "DeepORG compiler flow" >}}

{{< endband >}}

{{< band label="The compiler" title="A nested question becomes one statement." >}}

Ask for customers, their purchases, and each product's price. A resolver framework runs a query for the customers, then one for each customer's purchases, then one for each product. DeepORG parses the request, matches it to the schema it discovered, and produces one statement:

{{< hl sql >}}SELECT json_agg(__sj.json) AS customers
FROM customers AS c
LEFT JOIN LATERAL (
  SELECT sum(p.quantity * pr.price) AS total_spent
  FROM purchases p
  JOIN products pr ON pr.id = p.product_id
  WHERE p.customer_id = c.id
) __agg ON true
ORDER BY __agg.total_spent DESC NULLS LAST
LIMIT 5;{{< /hl >}}

The agent benefits from this more than a person does. It writes a compact query and gets back exactly the shape it asked for, in one round trip, with access rules already applied.

The exception is a join that crosses two databases or reaches a remote API. There the child is resolved after the parent result exists.

{{< endband >}}

{{< band id="capabilities" label="Using the engine" title="How to use the compiler in your application" >}}

Your application can send queries to DeepORG or call the compiler directly in Go.

{{< grid >}}

- **The account API.** Send a GraphQL query to DeepORG with your session. You get the same access rules as the agent.
- **The Go library.** Supply your own database connections, access rules and verified user identity.
- **Live updates.** You can subscribe to changes over Server-Sent Events and use a cursor to resume after a disconnect.
- **Saved queries.** DeepORG checks your current permissions each time you run a saved query.

- **Caching.** Response caching on Redis with an in-memory fallback and stale-while-revalidate. A change invalidates what it touched.
- **Sign-in.** DeepORG can verify signed tokens from an identity provider or manage local accounts.
- **Files and APIs as tables.** A bucket or an OpenAPI spec becomes something you can join.
- **Federation.** Every keyed table can be an Apollo Federation v2 subgraph.

{{< endgrid >}}

{{< endband >}}

{{< band label="The name" title="DeepORG was formerly GraphJin." >}}

The project grew from an engine into an agent built on that engine, and the name followed. The Go module is still named `graphjin`, for now. The npm package and the Docker images are published as `deeporg`, and under the old name as well. The command is `deeporg`, and `graphjin` still works as an alias.

```bash
curl -fsSL https://deeporg.io/install.sh | bash   # macOS and Linux
npm install -g deeporg                            # any platform
brew install dosco/deeporg/deeporg                # macOS
docker pull dosco/deeporg
```

It is Apache 2.0. Read it, fork it, run it without the agent.

{{< endband >}}

{{< band label="In the docs" title="Go deeper." >}}

- [The compiler](/core/compiler/) and the [query language](/core/query-language/).
- [Subscriptions](/core/subscriptions/) and [caching](/configure/caching-redis/).
- [Saved queries](/start/saved-queries/) and [production](/configure/environment-production/).
- [Federation](/integrations/federation/).
- [Go examples](https://pkg.go.dev/github.com/dosco/graphjin/core#pkg-examples) and [the source](https://github.com/dosco/deeporg).

{{< endband >}}
