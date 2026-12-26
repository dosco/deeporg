---
title: "Saved Queries"
description: "Run dynamic queries and deliberately save work for your own account."
nav_group: "start"
doc_kind: "guide"
weight: 40
---

## Run a query

The agent can write a new query for each question. DeepORG checks your membership and applies your account’s roles, row filters and source permissions when it runs. A query name helps you recognize the operation. Giving it a name never saves it or gives it permission to run.

For example, a member of account `42` can send a signed request to `POST /api/v1/accounts/42/graphql` with this query if their role can read the table.

```graphql
query RecentOrders {
  orders(limit: 5, order_by: { id: desc }) { id total }
}
```

You can change the fields and reuse the name. The server compiles the new text and checks access again. Include the account ID in the request path to select the account. See [Accounts](/start/accounts/) for switching and the unified inbox.

## Save work you want to reuse

If your role permits it, save a query as a `saved_query` in [`gj_artifacts`](/agentic/artifacts/). Fragments and workflows also live in the database. Another person can use the same name without changing your work. A saved query still runs with the caller’s current permissions. Watches that refer to a saved subscription resolve it as the watch owner.

There is no query directory to deploy or synchronize. A fresh installation never imports old query files. To repeat a report and deliver the result to teammates, set up a [routine](/start/deploy/#set-up-your-first-routine).
