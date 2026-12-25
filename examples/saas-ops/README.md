# SaaS Ops Demo

The fastest GraphJin demo, and the one **built into the binary**: a SaaS
company ops app on SQLite — no Docker, no containers, boots in seconds. Bare
`deeporg serve --demo` (no `--path`) extracts this exact project to
`./graphjin-demo` and runs it; from a repo clone you can also point at it
explicitly:

```bash
deeporg serve --demo                            # built-in, no clone
deeporg serve --demo --path examples/saas-ops   # from a repo clone
# Web UI:  http://localhost:8083/
# GraphQL: http://localhost:8083/api/v1/graphql
# MCP:     http://localhost:8083/api/v1/mcp
```

Put a model key (`OPENAI_API_KEY` / `ANTHROPIC_API_KEY` / `GOOGLE_APIKEY`) in
`./.env` and `--demo` auto-enables the agentic surface (server-side agent,
watches, artifacts).

## Walk through a weekly revenue report

Start the built-in demo from a fresh directory with an OpenAI key in your
environment, then open the **SaaS Ops walkthrough** in the console.

```sh
GO_ENV=agentic GJ_AGENT_MODEL=gpt-6-luna deeporg serve --demo
```

The walkthrough signs you into a dedicated demo account with synthetic data.
It opens with two calculations from the same subscription rows. Finance
reports **$14,600** from active subscriptions. Sales reports **$19,800**
because it also includes past-due subscriptions.

1. Draft a question for Finance, review the comparison of both choices, and send it.
2. Authorize one background continuation. Acting as the Finance reviewer,
   choose **Use active only**. The requester’s conversation gets the fresh report.
3. As the Sales publisher, adopt the active-only calculation. Endorse the
   shared formula as Finance and Sales, then publish it.
4. Create a Monday report and run its next scheduled check from the guide.
5. Restore Sales’ earlier formula and run the next check. Open **Inbox**
   to see why the linked report paused.

Each approval is a separate action. The guide advances the selected routine’s
next scheduled run so you can see the result during the session. Reloading
restores the recorded progress. To start a new walkthrough from scratch, run
the built-in demo in a new directory.

### Run the live evaluation

Run `scripts/agent-mrr-demo-eval.sh` from the repo root with
`OPENAI_API_KEY` and `TYPESAFE_API_KEY` in your environment or the root
`.env`. It builds and starts a fresh built-in demo, uses Luna for drafting
and continuing the report and Jev for review assistance, and checks both
totals against the database. It also verifies that the review waits for a
human decision, consensus requires both endorsements, and the routine pauses
with one Inbox item after Sales changes its calculation.

## What's inside

- **app** (SQLite): accounts, users, subscriptions, invoices, payments, support_tickets,
  usage_events — seeded with a small deterministic dataset. Meridian Robotics
  is the churn-risk anchor: failed payments, a breached-SLA urgent ticket,
  collapsing usage, and a renewal nine days out.
- **account_health_api** (API source): an OpenAPI spec
  (`specs/account-health.yaml`) joined to `accounts`, read as
  `accounts { account_health { health open_risk_count } }`. No real service
  stands behind it: `--demo` serves a four-account fixture itself on a free
  local port and prints the address at startup. Change `base_url` in `dev.yml`
  to point at your own server instead.
- **Saved queries**: `churn_risk_context`, `mrr_summary_context`,
  `ticket_sla_context` (also served as REST at `/api/v1/rest/<name>`).
- **Workflows**: `sla_breach_check`, `dunning_retry_check`.
  In agentic mode, [try a Finance checkpoint](../../AGENTIC.md#workflow-checkpoints)
  with `dunning_review` and `dunning_resolution`. The first sorts supplied
  invoices and prepares a private question. The second uses the decision
  to recommend a follow-up. Neither charges anyone.
- **Watches + artifacts** enabled (`gj_watch`, `gj_watch_event`,
  `gj_artifacts`; the `runbook` artifact kind is locked to demo policy
  refusals).
- **Four standing watches**, declared in `seed/watches.yml` and registered on a
  first run, so the demo starts with a populated watch inbox instead of an empty
  one. Three cover failed invoices, urgent-ticket SLA risk, and churn-risk
  accounts, and each fires immediately against the seeded data. The fourth
  reports on silence: no seeded ticket is critical, so it demonstrates absence
  detection a couple of minutes in. Each entry is exactly the input a
  `gj_watch(insert: {...})` mutation takes, so seeding uses the same public
  control-plane contract you would use by hand — as do DeepORG's reactive tasks.
  Delete `<path>/demo` to reset the demo, including its standing watches.

## Identity

In agentic mode the server verifies HS256 JWTs
(`auth.jwt.secret: saas-ops-demo-jwt-secret`); the smoke suite mints demo
tokens automatically. In plain dev mode header identity
(`X-User-ID` / `X-User-Role` / `X-Account-ID`) is trusted instead.

## Ask Support to choose the ticket order

Run the demo in agentic mode. Sign in with a verified JWT and ask the
lead to prepare an escalation list. Select **Ask a team**, choose
**Support**, turn on **Use the saved ranking question** and send it.
A different user with `groups: ["Support leads"]` in the same account
can answer in **Inbox → Needs my input**. Keep the original chat open
or return to it to see the fresh list. The saved query selects up to 20
open tickets with the earliest deadlines. Only the ticket ID, subject,
severity and deadline reach the thread. This example changes no tickets.

Try **Suggest a team** on “Which rule applies to ticket escalation?”
and “Which payments count toward monthly recurring revenue?” The demo
maps those questions to Support and Finance. For the saved ranking,
**Ask DeepORG to compare** shows a reviewer how many tickets would move
using their own access. Only **Send answer** shares the selected rule.

For live routing and reviewer tests against synthetic data, run
`scripts/agent-review-eval.sh` from the repo root. See the
[live evaluation setup](../../AGENTIC.md#live-review-evaluations).

## Smoke suite

```bash
examples/saas-ops/scripts/smoke.sh                # base checks
examples/saas-ops/scripts/smoke.sh --agent-eval   # + agent protocol evals
```

Because this demo boots in seconds, the shared smoke harness also uses it for
the missing-model-credentials check. It boots the demo with an intentionally
empty server key environment and verifies both MCP and REST fail closed with
`model_credentials_required`. Run that gate through
`scripts/demo-smoke-all.sh`.

See [PROMPTS.md](PROMPTS.md) for agent prompts to try interactively.
