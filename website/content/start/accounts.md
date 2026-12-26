---
title: "Accounts And Membership"
description: "Use one DeepORG sign-in across accounts, switch between them, and preview how existing work maps to DeepORG IDs."
nav_group: "start"
doc_kind: "guide"
weight: 23
---

You can belong to several accounts on the same DeepORG server. Open **Accounts** in the console and select the account where you want to work. Chat, tasks, watches and reviews use that account. **Inbox** brings reviews and notifications from all your accounts together and shows where each item came from. Opening a conversation takes you to its account.

## Add someone to an account

An installation admin can create an account in **Accounts**. The person who creates it manages its membership.

1. Have the teammate sign in to this DeepORG server. If you use local sign-in, send them an invitation from **Admin → Setup** first.
2. Ask them for the DeepORG user ID shown in their **Accounts** panel.
3. Switch to the new account, open **Accounts**, and enter that ID under **Add by DeepORG user ID**. The teammate can select the account the next time their console checks membership.

Removing a member blocks subsequent requests to that account, including old links. Adding the same member again starts a new membership. Work from the previous membership stays in the store and is inaccessible through the new membership.

The original account keeps using its existing sign-in, roles, and data permissions. Membership in an additional account grants access to that account's DeepORG work under the existing query policy. Installation admins still manage connections and permissions in **Admin → Setup**. A shared data source is governed by its configured table and row rules. Apply account-based row rules where the source contains separate tenants. A new account binds `$account_id` to `deeporg-account:<id>`. Existing account bindings keep their original values.

Guided routine setup, team report delivery, and local background review consent continue to use the original installation account. The account switcher also works with the existing chat, task and watch controls.

## Use an account in the API

Send the same session cookie or verified bearer token you already use. List the accounts with `GET /api/v1/accounts`. It returns one `user_id` and the account IDs and membership roles available to that sign-in. IDs are numeric identifiers returned as decimal strings so JavaScript can preserve the full value.

| Operation | Endpoint |
| --- | --- |
| List your accounts | `GET /api/v1/accounts` |
| Create an account as installation admin | `POST /api/v1/accounts` with `{"name":"Finance"}` |
| List members as account admin | `GET /api/v1/accounts/{id}/account-members` |
| Add or remove a member as account admin | `POST` or `DELETE /api/v1/accounts/{id}/account-members?user_id={user_id}` |
| Query or change work in an account | `POST /api/v1/accounts/{id}/graphql` |
| Ask the agent in an account | `POST /api/v1/accounts/{id}/agent` |
| Read notices across accounts | `GET /api/v1/inbox/notifications` |
| Open or mark an Inbox item | Use its `workspace_id` in `/api/v1/accounts/{id}/notifications/…` |

Account-scoped GraphQL subscriptions use server-sent events. Existing unprefixed integrations, including MCP, continue to use their original authentication scope.

## Preview the identity migration

Open **Accounts → Identity migration preview → Run preview** as an installation admin. The equivalent API is `GET /api/v1/setup/identity-migration`. It reads the existing DeepORG store and reports which records have one known numeric owner, which have no known owner, and which have competing matches. Have existing users sign in so the preview can see their verified login mappings.

The preview covers threads and runs, notifications, tasks, watches, approvals, artifacts, and human review requests. It also counts records whose old scope keys are hashes and need separate migration work. The report shows opaque references to unresolved owners and accounts. It does not copy records, change permissions, or write to your connected database.

For rollout details, see [the deployment guide]({{< relref "/start/deploy" >}}).
