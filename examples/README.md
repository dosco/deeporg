# GraphJin Example Demos

The fastest start needs no clone at all: `deeporg serve --demo` with no
`--path` extracts the built-in **saas-ops** demo (SQLite, zero Docker)
to `./graphjin-demo` and boots it in seconds.

```bash
deeporg serve --demo
```

The directories here are the full set of demos. From a repo clone, point
`--demo` at any of them with `--path`. Each is a self-contained vertical: one
command boots its databases (Docker containers and in-process emulators),
applies the schema DDL, seeds data, and starts the server:

```bash
deeporg serve --demo --path examples/<name>
# or: make demo DEMO_PATH=examples/<name>
```

Export a provider key (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, or `GOOGLE_APIKEY`) in the server environment to use the agent. The demo reads the sample data from the path you give it. The example definitions ship with DeepORG.

| Demo | Domain | Sources | Port | First boot |
| :--- | :--- | :--- | :--- | :--- |
| [coffee-roastery](coffee-roastery/) | Specialty coffee ops | Postgres + BigQuery-emu + TypeScript CodeSQL + workflows | 8080 | ~1-2 min (postgres pull) |
| [saas-ops](saas-ops/) — **built-in** (`deeporg serve --demo`) | SaaS company ops | SQLite (zero Docker) + workflows | 8083 | seconds |
| [corrugated-plant](corrugated-plant/) | Corrugated-box manufacturing | MySQL + BigQuery-emu + Python CodeSQL + JWT roles + workflows | 8081 | ~2-4 min (mysql pull) |
| [contoso](contoso/) | Retail stores, orders and sales | SQLite (zero Docker) | 8084 | seconds |
| [pcb-fab](pcb-fab/) | PCB design + fab | Postgres + Snowflake-emu + MongoDB + file source + OpenAPI supplier API + TypeScript CodeSQL | 8082 | ~3-5 min (postgres+mongo pull) |

## JSON seeds

Each database has a file named `seed/<source>.json`. For example, `seed/app.json`
loads only `app`. Put parent tables before their children. Each batch has a table
name and a nonempty array of rows. Use explicit `null` for optional fields so
Core can determine all batch columns from the first row.

```json
{
  "user_id": "demo-seed",
  "role": "user",
  "anchor": "2027-01-04",
  "batches": [
    {
      "table": "accounts",
      "rows": [
        {"id": 1, "name": "Meridian Robotics", "plan": "enterprise", "status": "churn_risk", "mrr_cents": 480000, "currency": "USD", "renewal_date": "2027-01-13", "last_active_at": "2027-01-02T09:00:00Z"}
      ]
    }
  ]
}
```

The optional anchor is day zero. The loader reads date and timestamp columns
from the source DDL and moves them by whole days to the current UTC day or
the pinned evaluation date. The example renews nine days after day zero.
Omit the anchor to load literal values. See [Contoso](contoso/seed/app.json).

For calendar data, a batch can name a Monday column with
`"week_start": "week_start"`. A batch can also declare fixed-width Go date
layouts in `date_prefixes`. Only the matching prefix moves. See the
[coffee batch codes](coffee-roastery/seed/roast_warehouse.json) and
[MongoDB timestamps](pcb-fab/seed/test_measurements.json). The demo runner
selects the direct writer for warehouse simulators and MongoDB. Omit
`user_id` and `role` for these sources.

To migrate an existing project, replace each JavaScript insert with a batch
of literal rows, put the seed identity at file level, then remove the old
`.js` file. Keep standing watches in `seed/watches.yml`. Both `env new-world`
and `env clone` write JSON directly.

On a failed first load, startup stops and removes the state directory created
by that attempt. Correct the file and retry. A verified demo reuses its data
and skips the seed files. To test changed fixtures without losing edits,
start the project in a fresh directory without `demo/` or `.graphjin/`.

## Smoke suites

Every demo ships an end-to-end smoke suite that exercises data queries, saved
queries, workflows, watches (create/fire/inbox), the artifact store (including
projection caps and locked kinds), structured agent refusals, role-gated
control-plane access, and automatic server-first model routing with MCP client
fallback:

```bash
examples/<name>/scripts/smoke.sh                # base checks
examples/<name>/scripts/smoke.sh --agent-eval   # + agent protocol evals (needs a model key)
```

The coffee-roastery demo also includes a lexical-versus-semantic catalog
comparison. It starts both configurations, uses deterministic embeddings by
default, and asserts synonym recall, real relationship paths, exact-match
precedence, unrelated-query gating, and zero document embeddings on warm
startup:

```bash
examples/coffee-roastery/scripts/semantic-smoke.sh
examples/coffee-roastery/scripts/semantic-smoke.sh --agent # deterministic REST agent + Ax/Goja coverage batch
examples/coffee-roastery/scripts/semantic-smoke.sh --live # real provider key required
```

Run everything in sequence with a summary table (Docker + `./.env` required):

```bash
make smoke-all
# scripts/demo-smoke-all.sh --only <name> for a single demo
```

The suites share one harness, [`lib/smoke-common.sh`](lib/smoke-common.sh):
transport/assert helpers, signed demo JWTs, stateful MCP
session helpers, and generic capability suites each demo composes with its own
domain checks. Model-resolution checks verify that missing GraphJin-owned
provider credentials fail closed with `model_credentials_required`.
