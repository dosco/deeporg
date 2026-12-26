---
title: "Accounts And Membership"
description: "Use one DeepORG sign-in across accounts, switch between them and control who has access."
nav_group: "start"
doc_kind: "guide"
weight: 23
---

You can belong to several accounts on the same DeepORG server. Open **Accounts** in the console and select the account where you want to work. Chat, tasks, watches and reviews use that account. **Inbox** brings reviews and notifications from all your accounts together and shows where each item came from. Opening a conversation takes you to its account.

## Starting fresh with DeepORG 4

**DeepORG 4 requires a fresh store for accounts and users.** There is no automatic migration. Keep your version 3 store, configuration and secret key together if you need to open the old installation again. Never point both versions at the same store. Your connected business databases can stay where they are.

- On a laptop, choose a new store with `export DEEPORG_STORE="$HOME/.deeporg-v4/store.db"`. Supply a fresh `DEEPORG_SECRET_KEY` of at least 32 characters from your secret manager and run `deeporg serve`. Keep these settings for every restart.
- In a container, mount a new volume. For a server that stores its settings in Postgres, give it an empty database and a new secret key. All copies of the new server need the same settings.

Set up the first admin, reconnect your sources and check your roles and row rules before inviting people. Recreate any routines and review permissions you need. Old sessions, invitations, conversations and approvals stay with version 3.

## Add someone to an account

An installation admin can create and manage accounts from **Accounts**. The person who creates an account joins it as an account admin.

1. Have the teammate sign in to this DeepORG server. If you use password sign-in, send an invitation from **Admin → Setup** first. They can sign in while they wait for access.
2. Ask them for the DeepORG user ID shown in **Accounts**.
3. Open the account’s member list, enter the user ID, choose **Member** or **Account admin**, and save. The account appears in the teammate’s switcher.

Account admins can manage members of their own account. Installation admins can manage membership in any account. They still need an active membership to open its work. The same rules apply to the first account created during setup.

## How account access works

Removing a member stops their access to that account, including open streams and pending background work. Their login and other memberships stay active. Adding them again starts a new membership. The new membership cannot reopen private work from the old one.

A password reset keeps the same DeepORG user ID. Removing the login itself and inviting the same email address again creates a new user. For external sign-in, DeepORG uses the verified provider and subject ID to identify the person. Account access comes from an active membership. Verified group claims apply to the account named by the provider’s account claim.

If several teams share a database, configure row rules for the data each team can see. New grants use DeepORG’s numeric IDs for `$user_id` and `$account_id`. Existing grants tied to an external provider’s source IDs keep using those verified IDs for database rules.

Use the switcher to choose where a routine runs. Its reviewer and report recipients must be members of that account. Each recipient also needs access to the approved calculation. People who sign in with a password can choose a named teammate for review and approve one background read to finish the work.

## Use an account in the API

Send the same session cookie or verified bearer token you already use. List the accounts with `GET /api/v1/accounts`. It returns your `user_id` and a list of accounts. Each entry has an account `id`, a `membership_id`, and a `role`. Installation admins also see `managed_accounts` for membership management. The membership ID changes when someone removes you and adds you back. IDs are numeric identifiers returned as decimal strings so JavaScript can preserve the full value.

| Operation | Endpoint |
| --- | --- |
| List your accounts | `GET /api/v1/accounts` |
| Create an account as installation admin | `POST /api/v1/accounts` with `{"name":"Finance"}` |
| List members as account or installation admin | `GET /api/v1/accounts/{id}/account-members` |
| Add or change membership | `POST /api/v1/accounts/{id}/account-members?user_id={user_id}&role=member` (or `role=admin`) |
| Remove a member | `DELETE /api/v1/accounts/{id}/account-members?user_id={user_id}` |
| Query or change work in an account | `POST /api/v1/accounts/{id}/graphql` |
| Ask the agent in an account | `POST /api/v1/accounts/{id}/agent` |
| Set up a reviewed routine | `GET` or `POST /api/v1/accounts/{id}/routines/setup` |
| Manage a routine’s recipients | `GET` or `PUT /api/v1/accounts/{id}/routines/delivery?watch={watch-id}` |
| Read notices across accounts | `GET /api/v1/inbox/notifications` |
| Open or mark an Inbox item | Use its `workspace_id` in `/api/v1/accounts/{id}/notifications/…` |

Authenticated GraphQL subscriptions on a server with accounts use server-sent events. Include the account ID in API and MCP requests so the request always targets the intended account. The unprefixed work endpoints are available when you have only ever belonged to one account and still have access. Opening an item from Inbox uses the account that sent it.

For setup instructions, see [the deployment guide]({{< relref "/start/deploy" >}}).
