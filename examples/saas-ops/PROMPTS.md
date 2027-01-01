# SaaS Ops Demo Prompts

Use these prompts after starting the demo with:

```bash
deeporg serve --demo --path examples/saas-ops
```

To verify the same surfaces from the command line, run:

```bash
examples/saas-ops/scripts/smoke.sh
```

Add `--agent-eval` for stricter agent protocol evals. The shared
`scripts/demo-smoke-all.sh` gate also reboots this demo without server
credentials to verify the fail-closed MCP and REST missing-credentials
responses.

## Churn Risk

Which accounts are most at risk of churning? Use failed payments, renewal
dates, and recent usage, and explain the ranking.

Useful saved query: `churn_risk_context`

Run `dunning_retry_check` without an invoice list for the current retry and escalation decisions.

## MRR Review

Summarize MRR by plan and flag any account with failed payments.

Useful saved query: `mrr_summary_context`

Run `dunning_retry_check` without an invoice list for the current retry and escalation decisions.

## SLA Triage

Which open support tickets are past or nearest their SLA? Who opened them, and
which account do they belong to?

Useful saved query: `ticket_sla_context`

Run `sla_breach_check` without a ticket list to check all visible open tickets.

## Standing Watches

Create a watch that tells me when support ticket statuses change, then show my
unseen watch events and mark them reviewed.

Useful roots: `gj_watch`, `gj_watch_event`

Useful help: `query_catalog(id: "help:watches")`
