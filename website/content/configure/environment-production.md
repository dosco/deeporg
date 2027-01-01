---
title: "Environment And Production"
nav_title: "Production Deploy"
description: "Run DeepORG with a local SQLite store or a shared PostgreSQL store."
nav_group: "configure"
doc_kind: "reference"
weight: 70
---

The DeepORG binary bundles a deployment skill for coding agents. Run
`deeporg skills show deeporg-deploy` before starting the server for guidance on
local installs, Docker, Cloud Run, AWS, Cloudflare, Azure and Kubernetes.
`deeporg mcp add` also installs the skill for the selected client.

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

## External scheduling

DeepORG stores each schedule in its installation database. The GraphQL mutation below
sends an Inbox event on Mondays at 4:30 PM Vancouver time. Scheduled reports and agent
routines use the same clock and run with their saved owner's current permissions.

```graphql
mutation {
  gj_watch(insert: {
    name: "monday_reminder"
    schedule: { cron: "30 16 * * 1", timezone: "America/Vancouver" }
    delivery_json: { kind: "inbox" }
  }) {
    id
    next_fire_at
    status
  }
}
```

The built-in scheduler runs while the service has CPU. On Cloud Run, use an
instance with [CPU outside of requests and a minimum instance count](https://cloud.google.com/run/docs/configuring/billing-settings)
or configure external scheduling. Cloud Run needs an incoming request to bring a
service up from zero. Redis can coordinate running workers, and a Redis queue
still needs a consumer that is running. [Cloud Run autoscaling](https://cloud.google.com/run/docs/about-instance-autoscaling#instance-based-billing-and-autoscaling)

To use an external clock, set `DEEPORG_SCHEDULER_MODE=external` on every serving
replica and leave `DEEPORG_TASK_QUEUE` unset. Keep watches enabled with
`watches.runner: all` for schedules. Startup logs report how to trigger a pass.
You can use either of the following ways to trigger one pass for the entire installation.

### HTTP on Cloud Run

1. Set `DEEPORG_SCHEDULER_TICK_TOKEN` on DeepORG to a secret of at least 32 characters.
   Generate it separately from the installation secret, for example with
   `openssl rand -hex 32`.
2. Create one [Cloud Scheduler HTTP job](https://cloud.google.com/run/docs/triggering/using-scheduler)
   with a schedule such as `* * * * *`. Send an empty `POST` to
   `https://YOUR-SERVICE.run.app/internal/deeporg/tick`. Set
   `X-DeepORG-Tick-Token` to the same secret. Treat job settings that contain the
   header as credentials. For a service protected by Cloud Run IAM, also
   configure OIDC using an account with Cloud Run Invoker access and the base
   service URL as the audience.
3. Set both the Cloud Run request timeout and the scheduler attempt deadline
   long enough for your reports and routines. Use 16 minutes for each if you
   want to allow DeepORG's full 15-minute tick budget.
4. Run the scheduler job once and verify that it returns HTTP `204`. Create a
   short-lived test watch and confirm that its event appears in Inbox at the
   expected time. A `204` confirms a pass completed. Inspect the watch event for
   the delivery result.

The route is enabled only with external mode and a token. `401` means the token
was missing or incorrect. `503` means the pass could not finish, for example
because the engine was unavailable, the tick timed out, or the same replica was
already running a tick. Once a replica has recorded an occurrence, retrying the
tick does not create a second event for it.

### Cron or a scheduled job

Run `deeporg tick` with the same `DEEPORG_STORE`, `DEEPORG_SECRET_KEY` and source
credentials as the service. It opens the installation, processes work and exits.
A failed pass exits with an error. Schedule the command with cron, a Kubernetes
CronJob, or a [scheduled Cloud Run Job](https://cloud.google.com/run/docs/execute/jobs-on-schedule).
Use a shared database for separate containers. For local cron, both processes
can use the same SQLite file. Leave the tick token unset for CLI-only scheduling.

External ticks handle time-based watches, recurring reports, one-time
follow-ups, pending watch deliveries, task verification and approval outcome
checks. Work starts on the first successful pass after its due time. When
several occurrences of a watch pass during downtime, DeepORG runs one overdue
occurrence and advances the schedule. Subscription-based watches still need an
active process to monitor data changes between requests.

## Check access

Sign in as a regular member and check which tables and rows the account can see. Check another account with narrower access. Remove a test member and verify that their old links stop working. [Set up and deploy](/start/deploy/) walks through the console.

Version 4 runs only the agent server. Remove `DEEPORG_CONFIG`, old mode selectors, config directory mounts and query directories from the deployment. The [settings guide](/configure/how-it-works/) covers administration and backups.
