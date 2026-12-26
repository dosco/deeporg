---
title: "How Configuration Works"
description: "How the installation stores settings and how an administrator changes them."
nav_group: "configure"
doc_kind: "concept"
weight: 10
---

DeepORG keeps its settings in the same database as its accounts. When the server starts, it reads that database and prepares the agent. It never searches the working directory for a project.

## Start a new installation

Give the server a persistent `DEEPORG_SECRET_KEY` and start `deeporg`. The [quick start](/start/quick-start/) walks you through creating the first administrator, connecting a database and choosing a model. For a shared deployment, see [the environment settings](/configure/environment-production/).

## Change a setting

In **Admin → Setup**, connect a source, choose a model or change access. An agent can propose a change for an administrator to review. The server checks the administrator’s permission again before applying the change. The configuration view redacts secrets.

The configuration examples in these guides show parts of the stored settings. For example, a database source might look like this.

```yaml
sources:
  - name: orders
    kind: database
    type: sqlite
    path: /data/orders.db
    default: true
    read_only: true
```

That path identifies the data the agent can query. The settings themselves stay in the DeepORG store.

## Manage the stored document

Run `deeporg config export` with the same environment as the server. It prints YAML with `gjsecret://` references for source credentials. Keep the output private. It can still contain internal addresses, access rules and other sensitive settings.

To set a source credential, supply its value through a protected input to `deeporg config apply`. For TLS, provide PEM text in `server_cert`, `client_cert` and `client_key`. Snowflake takes `private_key_pem` and an optional `key_passphrase`. DeepORG encrypts each credential in the installation database and puts a reference in the settings. The connector receives the value when it opens the source.

Keep references unchanged when editing other settings. To rotate a credential, replace its reference with the new value. Changing a source name, destination or connection string requires supplying the associated credentials again. Removed or replaced references stop working. Back up the database and keep `DEEPORG_SECRET_KEY` separately. An export alone cannot restore credentials.

`deeporg config apply` reads a complete replacement from standard input, validates it and checks the store version before writing. If another administrator changes settings during the edit, export the current settings again before retrying. Restart the server to pick up a replacement made from the command line.

A replacement cannot change the installation address, signing credentials, authentication policy or store location. Supplying a partial document can remove settings that you omit. For a single change, use Setup.

## What each person can query

DeepORG resolves the login to a numeric user ID and checks membership in the selected account. The user’s role, row filters and source permissions govern [dynamic queries](/start/saved-queries/). A connection can be shared across accounts. Set row rules on the connected database to separate customer data.
