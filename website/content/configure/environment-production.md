---
title: "Environment And Production"
nav_title: "Production Deploy"
description: "Run DeepORG with a local SQLite store or a shared PostgreSQL store."
nav_group: "configure"
doc_kind: "reference"
weight: 70
---

## Choose a store

DeepORG 4 needs an empty store for a new installation. Keep older installations separate. [Accounts](/start/accounts/) explains what to recreate.

| Variable | What it does |
| --- | --- |
| `DEEPORG_SECRET_KEY` | Required. Supply the same secret of at least 32 characters on every start and every replica. |
| `DEEPORG_STORE` | A SQLite database path or a PostgreSQL connection string. The default is `~/.deeporg/store.db`. Relative paths start in the process working directory. |
| `DEEPORG_HOME` | Sets the directory for the default SQLite store when `DEEPORG_STORE` is unset. |
| `DEEPORG_LISTEN` | The address and port. The local default is `127.0.0.1:8080`. The server image listens on all interfaces. |
| `DEEPORG_LOG_LEVEL` | Sets the startup log level. The default is `warn`. |
| `DEEPORG_NO_BROWSER` | Set this on a server to skip opening a browser. |

Generate a secret once with `openssl rand -hex 32`. Save the result in a secret manager and have it supply `DEEPORG_SECRET_KEY` to the process. Keep a backup of both the database and the key. Losing the key makes the encrypted settings unreadable.

## Run it on a server

With the secret supplied by your service manager, a single server can use a persistent SQLite volume.

```bash
export DEEPORG_STORE=/var/lib/deeporg/store.db
export DEEPORG_LISTEN=127.0.0.1:8080
deeporg serve
```

For multiple servers, set `DEEPORG_STORE` to the same PostgreSQL address and supply the same secret to every instance. Put HTTPS in front of the service before inviting your team. Treat the first setup link as a password.

## Check access

Sign in as a regular member and check which tables and rows the account can see. Check another account with narrower access. Remove a test member and verify that their old links stop working. [Set up and deploy](/start/deploy/) walks through the console.

Version 4 runs only the agent server. Remove `DEEPORG_CONFIG`, old mode selectors, config directory mounts and query directories from the deployment. The [settings guide](/configure/how-it-works/) covers administration and backups.
