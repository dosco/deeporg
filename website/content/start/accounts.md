---
title: "Accounts And Membership"
description: "Use one DeepORG sign-in across accounts, switch between them and control who has access."
nav_group: "start"
doc_kind: "guide"
weight: 23
---

You can belong to several accounts on the same DeepORG server. Open **Accounts** in the console and select the account where you want to work. Chat, tasks, watches and reviews use that account. **Inbox** brings reviews and notifications from all your accounts together and shows where each item came from. Opening a conversation takes you to its account.

The [permissions walkthrough](/permissions/) shows how to check who has access and preview a temporary grant.

## Starting fresh with DeepORG 4

**Use a fresh installation store for the redesigned access controls.** Keep the previous store, configuration, and key with its original binary. Set up accounts and invites on the new installation. Your connected business databases can stay where they are.

- On a laptop, choose a new store with `export DEEPORG_STORE="$HOME/.deeporg-v4/store.db"`. Supply a fresh `DEEPORG_SECRET_KEY` of at least 32 characters from your secret manager and run `deeporg serve`. Keep these settings for every restart.
- In a container, mount a new volume. For a server that stores its settings in Postgres, give it an empty database and a new secret key. All copies of the new server need the same settings.

Set up the first admin, reconnect your sources and check your roles and row rules before inviting people. Recreate any routines and review permissions you need. Old sessions, invitations, conversations and approvals stay with version 3.

## Add someone to an account

An installation admin can create and manage accounts from **Accounts**. The person who creates an account joins it as an account admin.

1. Open **People & access → Invitations**. Enter the teammate’s email, choose **Member** or **Account admin**, and pick an access profile and team if they need them.
2. Select **Review invitation**, check the account and access, then choose **Create invite link** and send it to the teammate. The link expires after seven days and works once. A new link for the same address in this account replaces the previous one.
3. The teammate opens the link, signs in with the invited address and accepts. On a password-based installation, a new teammate can choose a password on that same page. With single sign-on, the provider must verify the invited email. DeepORG opens the account for them when they join.

Account admins can manage members of their own account. Installation admins can manage membership in any account. They still need an active membership to open its work. The same rules apply to the first account created during setup.

Use **Pending invitations** to revoke an unused link. Removing an inviter’s account-admin authority invalidates the outstanding links they issued through that membership. Issue a fresh invitation if its access label’s permissions change or the selected team is archived. An invitation set to **No data access** gives the teammate no source access. If you choose **Use account default**, the invitation records the current profile. A team invite adds an ordinary team member. Use the team settings to grant reviewer or publishing rights separately. Issuing, revoking, and accepting invitations appears under **Invitation history**.

New people need an invitation or an admin-provisioned login. Existing teammates keep their login when they accept an invitation to another account. You can also add a person who already has a DeepORG user ID from the account’s member list.

## How account access works

Removing a member stops their access to that account, including open streams and pending background work. Their login and other memberships stay active. Adding them again starts a new membership. The new membership cannot reopen private work from the old one.

A [shared conversation](/agentic/sharing/) belongs to the specific membership you shared it with. If someone leaves and rejoins, share again to issue a new link with their current permissions. The old link stays closed.

A password reset keeps the same DeepORG user ID. Removing the login itself and inviting the same email address again creates a new user. For external sign-in, DeepORG uses the verified provider and subject ID to identify the person. Account access comes from an active membership. Verified group claims apply to the account named by the provider’s account claim.

If several teams share a database, configure row rules for the data each team can see. Database rules use DeepORG’s numeric IDs for `$user_id` and `$account_id`. A verified external provider still handles sign-in and can supply account-scoped groups.

Use the switcher to choose where a routine runs. Its reviewer and report recipients must be members of that account. Each recipient also needs access to the approved calculation. People who sign in with a password can choose a named teammate for review and approve one background read to finish the work.

## Limit the sources an account can use

In **People & access**, choose an account and open **Data sources**. An installation admin can set the account's source ceiling. Choose which sources the account can read and where it can also write. Then choose the data roles the account admin can use in access labels. The ceiling applies to everyone in the account, including its admins and background routines.

A new account starts with an empty ceiling. After connecting a database, allow the source in the account and assign a label to the people who need it.

## Give members an access label

After the installation admin sets the ceiling, an account admin can define labels and assign them to active members of that account. Each label uses one of the delegated data roles and can narrow the account's source access further. If you use a role query or identity-provider roles, the installation admin can delegate **Verified identity roles**. DeepORG checks the resolved roles against the data roles already delegated to the account.

For example, create an **Operations analyst** label with **Read** for Billing and Finance and **Read and write** for Ops. In **Setup → Roles**, open **Write restrictions for tickets** on the data role. Block insert, upsert, and delete to leave the ticket updates allowed by the Ops source. Hide any Ops tables Casey should have no access to, or block all four write operations on tables Casey should only read. Assign the label to Casey in this account. Casey can have a different label in another account.

A label applies the selected data role together with the account and label source limits. Database rules still decide which tables, rows, columns, and operations are available. Members without a label can still use permitted account features such as Inbox and reviews. Source data requires an assigned label.

Each member has one label per account. Lowering the account's source ceiling removes excess grants from existing labels. Removing a delegated data role clears the labels that used it and their assignments. Increasing the ceiling later leaves those removed grants revoked. Set a default label to assign it automatically when someone joins. An explicit assignment can override it. Removing a member revokes their assigned label. Adding them again starts a new membership with the current default or the label you select.

## Create teams and choose reviewers

An account admin can create a team, add members, and choose who can review and who can publish team definitions. Review topics help DeepORG suggest a destination. Send a routine or a question to the team and an eligible reviewer receives it in the existing Inbox. If model assistance is enabled, the model can suggest a choice. The reviewer makes the decision.

Team members can use the team’s published definitions through their own data permissions. A team assignment does not grant source access. Reviewing and publishing are separate permissions, and a reviewer cannot approve their own request. Removing the reviewer role cuts off pending review access. Archiving a team retires its review destination and keeps its ID reserved for its history.

## Apply changes together and view their history

Edit the account description, labels, people, and teams in one draft. Add a change comment and select **Apply changes** to save the draft. If a change fails or someone else saves first, the whole draft stays unapplied.

Open **Access history** to see who changed access, when they changed it, and what their comment said. An account admin can read the history for the account they manage. An installation admin can read any account's history.

## Use an account in the API

Send the same session cookie or verified bearer token you already use. List the accounts with `GET /api/v1/accounts`. It returns your `user_id` and a list of accounts. Each entry has an account `id`, a `membership_id`, and a `role`. Installation admins also see `managed_accounts` for membership management. The membership ID changes when someone removes you and adds you back. IDs are numeric identifiers returned as decimal strings so JavaScript can preserve the full value.

| Operation | Endpoint |
| --- | --- |
| List your accounts | `GET /api/v1/accounts` |
| Create an account as installation admin | `POST /api/v1/accounts` with `{"name":"Finance"}` |
| List members as account or installation admin | `GET /api/v1/accounts/{id}/account-members` |
| Add or change membership | `POST /api/v1/accounts/{id}/account-members?user_id={user_id}&role=member` (or `role=admin`) |
| Remove a member | `DELETE /api/v1/accounts/{id}/account-members?user_id={user_id}` |
| Issue or list account invitations | `POST` or `GET /api/v1/accounts/{id}/account-invites` |
| Review and confirm issuance | `POST /api/v1/accounts/{id}/account-invites/preview` then `POST /api/v1/accounts/{id}/account-invites/confirm` |
| Check a read as the current member | `POST /api/v1/accounts/{id}/access/check-read` with `source` and an optional `table` |
| Revoke a pending invitation | `DELETE /api/v1/accounts/{id}/account-invites?id={invite-id}` |
| Preview or accept an invitation | `POST /api/v1/account-invite` with `action` of `preview` or `accept` and the link’s `token` |
| Read or save the account ceiling, labels, assignments and teams | `GET` or `PATCH /api/v1/accounts/{id}/account-access` |
| Read access history | `GET /api/v1/accounts/{id}/account-access?history=1` |
| Query or change work in an account | `POST /api/v1/accounts/{id}/graphql` |
| Ask the agent in an account | `POST /api/v1/accounts/{id}/agent` |
| Set up a reviewed routine | `GET` or `POST /api/v1/accounts/{id}/routines/setup` |
| Manage a routine’s recipients | `GET` or `PUT /api/v1/accounts/{id}/routines/delivery?watch={watch-id}` |
| Read notices across accounts | `GET /api/v1/inbox/notifications` |
| Open or mark an Inbox item | Use its `workspace_id` in `/api/v1/accounts/{id}/notifications/…` |

To save access through the API, fetch the account-access view first. Submit a patch with its current `policy.version`, the changes to apply together, and an optional comment. Use `after_user` with the returned `next_after_user` to page through members. Installation admins control `source_ceiling` and `label_roles`. Use `{}` to block all sources. Set `default_label` to a label ID or clear it with an empty string. In a ceiling or label, a source value of `false` permits reads and `true` also permits eligible writes. Omit a source to exclude it. Assign labels and team permissions using each member’s `membership_id`. Saving with an outdated version returns a conflict so changes made in another tab are preserved.

To prepare an invitation for review, send `email`, `role` (`member` or `admin`), and optional `label_id`, `team_id`, and `comment`. Confirm with the normalized choices, version and review value. The confirmation response includes the secret link. The existing direct issue endpoint remains available. A revoke request can include a `comment`. An existing user accepts using their signed-in session. An invited new password user can send `password` with their acceptance and will receive a session on success.

Authenticated GraphQL subscriptions on a server with accounts use server-sent events. Include the account ID in API and MCP requests so the request always targets the intended account. The unprefixed work endpoints are available when you have only ever belonged to one account and still have access. Opening an item from Inbox uses the account that sent it.

For setup instructions, see [the deployment guide]({{< relref "/start/deploy" >}}).
