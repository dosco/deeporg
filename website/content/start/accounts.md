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

An installation admin can create an account in **Accounts**. The person who creates it manages its membership.

1. Have the teammate sign in to this DeepORG server. If you use local sign-in, send them an invitation from **Admin → Setup** first.
2. Ask them for the DeepORG user ID shown in their **Accounts** panel.
3. Switch to the new account, open **Accounts**, and enter that ID under **Add by DeepORG user ID**. The teammate can select the account the next time their console checks membership.

Removing a member blocks subsequent requests to that account, including old links. Adding the same member again starts a new membership. Work from the previous membership stays in the store and is inaccessible through the new membership.

## How account access works

Everyone has a home account. For local sign-in, this is the account for the installation. When a person resets their password, their user ID stays the same. If you remove a login and invite the same email address again, the person gets a new user ID.

An external login is identified by the provider and its subject ID. A person's email address alone never joins two logins. The provider's verified account claim determines which home account they can open. If that claim changes, the same user can have a different home account.

The account switcher changes where DeepORG stores your work. Installation admins manage connections and data permissions in **Admin → Setup**. An additional account has its own member list. Its admin can manage that list without gaining installation admin permissions.

If several teams share a database, configure row rules for the data each team can see. In the local home account and in additional accounts, `$user_id` and `$account_id` use DeepORG's numeric IDs. An external home account uses the verified source IDs for those rules. Check these values against the columns your rules use.

Guided routine setup, team report delivery and local background review consent use the home account. You can switch accounts for chat, tasks and watches.

## Use an account in the API

Send the same session cookie or verified bearer token you already use. List the accounts with `GET /api/v1/accounts`. It returns your `user_id` and a list of accounts. Each entry has an account `id`, a `membership_id`, a `role` and a `home` flag. The membership ID changes when someone removes you and adds you back. IDs are numeric identifiers returned as decimal strings so JavaScript can preserve the full value.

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

Authenticated GraphQL subscriptions on a server with accounts use server-sent events. A request without an account in the path, including an MCP request, uses your home account. Opening an item from Inbox uses the account that sent it.

For setup instructions, see [the deployment guide]({{< relref "/start/deploy" >}}).
