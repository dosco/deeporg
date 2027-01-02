# GraphJin Agent Guide

This document is a guide for AI agents working on the GraphJin codebase. It outlines the architectural patterns, coding conventions, and common tasks associated with maintaining and extending this library.

## DeepORG is a general-purpose agent platform

Business questions are one use case. A biotech or pharmaceutical team might compare study reports, a coffee roaster might plan batches, a PCB manufacturer might investigate inspection failures, and an accounting firm might reconcile a ledger. Design shared capabilities for the work these teams have in common.

Keep GraphJin Core operations and shared worker skills independent of any one industry. Discover the organization's vocabulary, data, tools, permitted actions and approval rules from its authorized catalog, configuration and context. Keep specialized knowledge in the relevant definitions, workflows, skills and examples. Never assume a particular schema, unit, business metric or job title in shared code.

Vary the domains in documentation and examples. Show what a person can ask, what the agent can do and where it needs more evidence or human approval.

## Communicating with people

Write for someone who may only read the first few lines. Lead with the answer, result or decision they need. When asking for a decision, name the action, say what it will affect and explain what happens next. Use familiar words and concrete details. Put the evidence and full comparison behind a link or a disclosure when the first view can stand on its own. A clearly labeled action can record explicit consent on its own when the person can see exactly what it authorizes and the service checks their authority.

## Architectural Overview

GraphJin is a compiler that turns GraphQL into database queries. For SQL databases, it generates SQL. For MongoDB, it generates a JSON DSL that is translated to aggregation pipelines. It is NOT a typical ORM or resolver-based GraphQL server.

-   **Core Philosophy**: Push as much work as possible to the database.
-   **No Resolvers**: Data fetching is done via a single generated SQL query. Do not add resolvers for database fields.
-   **Schema Driven**: The database schema (`sdata`) is the source of truth.

## Directory Structure & Responsibilities

| Path | Component | Responsibility |
| :--- | :--- | :--- |
| `core/api.go` | **Public API** | The only entry point for users. Changes here are breaking. |
| `core/core.go` | **Engine** | Internal orchestration, initialization, and state management. |
| `core/internal/sdata` | **Schema** | Metadata about tables, columns, and relationships. Graph traversal logic. |
| `core/internal/qcode` | **IR Compiler** | Front-end compiler. Parses GraphQL -> `QCode` (Intermediate Representation). |
| `core/internal/psql` | **SQL Compiler** | Back-end compiler. `QCode` -> SQL. Handles dialect differences. |
| `core/internal/dialect` | **Dialect Interface** | Database-specific SQL generation methods. Each dialect implements this interface. |
| `core/internal/graph` | **GraphQL Parser** | Lexer and parser for GraphQL input. Builds AST. |
| `core/internal/jsn` | **JSON Processing** | High-performance JSON parsing and filtering utilities. |
| `serv/` | **HTTP Service** | Account-scoped HTTP APIs, GraphQL and SSE subscriptions. |
| `auth/` | **Authentication** | JWT verification with generic keys, Auth0, Firebase or JWKS. |
| `cmd/` | **CLI Tool** | Command-line interface for migrations, deployment, and management. |
| `serv/store_settings.go` | **Stored settings** | Loads the encrypted configuration document from the installation database. |
| `wasm/` | **WebAssembly** | WASM build for NodeJS integration. |
| `mongodriver/` | **MongoDB Driver** | Custom database/sql-compatible driver for MongoDB. Translates JSON DSL to aggregation pipelines. |

## Build Commands

```bash
make build    # Build for current platform
make test     # Run tests (requires Docker for database containers)
make lint     # Lint code
make gen      # Generate code (stringer, etc.)
```

## Coding Guidelines

### Bots, threads and tasks

Read [Bots, threads and tasks](docs/THREAD-TASKS.md) before changing a speaker, bot context, assignment or delivery path. A bot speaks, a thread holds the conversation, a Blueprint describes the work, a task assigns it, a permission limits what can run and Inbox reaches the accountable person.

- Use `threadBotID` and `bindThreadBot` for private turns. Resolve primary bots from the current account and membership. A speaker ID never authorizes a read or write.
- Reuse the versioned conversation roster, `conversationReaders` and `conversationProofAllowed` for shared work. Recheck current access when reading old replies. Keep private history, personal notes and owner decisions out of shared inputs.
- Keep task grants in the permission framework and checks between owners in Blueprint protocols. Review any new path from model input to saved history, replay, notifications and shared output.

### Reporting work to Pulse

Use the [shared work records](docs/proposals/pulse.md#collection-contract) for every new agent, worker, capability or Blueprint. Keep Pulse a read-only consumer. Do not add per-tool callbacks, agent-name lists, prompt instructions or a second event stream.

- Settle a conversation turn through the existing thread run and journal. Preserve one final result per logical delegation in [Response.DelegationCounts](agent/activity.go). A worker session can span many requests. Resumes, retries, tool calls and intermediate messages must not inflate the count. If the delegation protocol changes, update the shared summary and its replay test together.
- Keep decision, execution and outcome evidence in the existing approval, task verification and standing monitor records. Preserve exact links, owner, account, access scope, revision and timestamps. A reply or committed change alone cannot prove recovery. Register a new standing workflow through the normal Blueprint registry.
- Create proposals with [`insertApproval` or `approvalInsert`](serv/approval_wait.go). Preserve the assigned bot and pinned Blueprint when known. Close human waiting time in the first guarded transition out of pending. Retries and execution must preserve that boundary. See [approval waiting history](docs/proposals/pulse.md#approval-waiting-history).
- Test the new path with [Pulse](serv/pulse_explore.go) or its underlying record reader. Check success, failure, replay and access loss. Keep prompts, answers, traces and private evidence out of summaries. If a new lifecycle cannot use an existing record, document the gap and add one authorized, bounded reader for that lifecycle.

### Choosing a database operation for DeepORG

**Use GraphJin Core for database operations across the service, agents, CLI, CodeSQL and console.** Before writing SQL, assembling GraphQL strings or implementing a transaction, retry loop or polling worker, check [Core data features](core/DATA_FEATURES.md), [reusable operations](core/DATA_OPERATIONS.md) and [DeepORG examples](docs/STORE.md#where-deeporg-uses-core-data-operations). Check the actual source, permissions, table policies and required storage. Reuse the existing domain helper when it already supplies the guarantee.

- Build application-owned operations with [`core/gql`](docs/GO.md#building-queries-in-go). Use `gql.From`, `gql.Roots`, `gql.Param` or `gql.Bind` and `Run` or `RunWith`. Keep user and saved documents on the normal engine with the caller's context, variables and namespace. Preserve Core result extensions, including write outcomes on errors.
- For fixed console operations edit [the Go generator](serv/internal/tools/consolequeries/main.go), run `go generate ./serv/webui.go` and rebuild the embedded console. Pass values as GraphQL variables.
- Use the private installation store helpers in section 9 for service-owned rows. For trusted tools on existing tables use `core.InspectStoreCompiler` or `engine.StoreCompilerForSource` with the narrowest table set. These compilers lack caller authorization. Never route user documents through them.

| Need | Use in Core |
| --- | --- |
| Guard a write against stored values or a missing target | `.Require(...)` or `.RequireOne()`. Check `core.ErrMatchCount`. |
| Edit, merge, compare or undo a revision | `.IfRevision()`, `.MergeFrom()`, `.History()`, `.Undo()`. For recoverable deletion configure soft delete and use `.Restore()`. |
| Commit multiple writes on one source | Use `gql.ChangeSet` for physical table writes. A verified reserved role can join the store transaction through `withStoreTx` and `core.RunCacheTransaction` or `core.RunSQLiteTransaction`. Use serializable isolation for guarded watch changes on MySQL and MariaDB. Managed roots have their own handlers. |
| Enforce an invariant or transition | Register `gql.Action` with `gql.ActionCheck` or `core.OptionSetStateMachines`. Invoke with `gql.Call`. For [private actions](serv/store_actions.go) require the verified internal role, build against the staged runtime and call `runStoreAction` outside caller-owned transactions. |
| Review a database mutation | `.PreviewMutation()` and `ApplyReviewedMutation` for transactional effects within the proof's lifetime. For [durable approvals](serv/approval_targets.go) derive the count and full selection with `gql.MutationTargets` and store the `PreviewRowsTx` digest. Use `GraphQLWithReviewedReceipt` and `InspectReviewedMutationReceipt` on supported sources with receipt storage. Use `ApplyReviewedRowsTx` when the decision needs service-specific checks in the source transaction. |
| Retry or recover writes | `.Receipt()` for one source. Across sources use `.Recoverable()`, inspect `ChangeSetWrites` even on error and resume with identical inputs and identity. Use `gql.CompensatingAction` for guarded inverses after a recorded rejection. |
| Inspect permissions and bound work | `.Permissions()` or `.Contract()` for a row, `.Explain()` or `ExplainDocument` for an operation. Always authorize execution. Use `.BudgetWithDatabaseCalls()` or `core.WithDatabaseCallBudget` for limits. |
| Reach a desired business row state through registered actions | Use `gql.Goal` with keyed roots and `.Want()`. Register trusted actions through [goal planning configuration](docs/GOAL-PLANNING.md) and reuse owner approval and receipt recovery. For stale runs use `PlanGoalRepair` and `PrepareGoalRepair` with a separately reviewed replacement. Keep the predecessor and replacement runs and claim them atomically. Use an atomic change set when steps need one commit. |
| Read across sources, compute or page | `.Database()`, relationships and `gql.Roots`, `core.Table.Computed` for shared numeric projections and filters, `ExecuteReportPage` for authorized report pages. |
| Read past values | `.AsOf()` uses configured validity intervals. `.HistoryAt()` uses the audit journal for a currently visible row. |
| Keep results current | `core.WithoutDataCache` for dynamic agent queries, `.Fresh()` for a fresh query, `.Live()` or `.SyncQuery()` for keyed lists, `ReadMutationEvents` with a durable checkpoint when every commit matters. Reuse [cache replay](serv/cache_mutation_events.go) for provisioned event sources. |

For [metric watch edits](serv/metric_watch_history.go), keep runtime readings separate from the journal. Use `CheckRowMerge` when the combined edit must pass domain validation before the guarded save. Keep [archived documents](serv/document_archive.go) behind the owner and evidence checks. Include the active-row guard in private compiler writes, which bypass Core soft delete. Reuse [Inbox synchronization](serv/inbox_sync.go) for the authorized notification list and recheck membership before sending changes.

Bind artifact edits to the observed revision and owner scope. Pin subscription work to the watch definition it started from. Commit the event and checkpoint together before dispatching any enrichment or delivery. Goal previews can discover caller-visible action signatures even in investigation mode. Preserve those signatures in prepared catalog detail. Use `ResolveGoalTargets` to match discovery by source, schema and table, and verify reachable outcomes with Core.

Keep domain guarantees such as encrypted multi-table settings history, approval evidence across restarts and replay of external results. Core receipt replays acknowledge the commit and omit the original payload. For a missing reusable database operation, extend Core and test the affected dialects. Explain any necessary driver-specific exception at the call site. Verify scope, stale writes, rollback and replay as applicable.

### 1. Adding New SQL Features
To add support for a new SQL feature (e.g., a new aggregation or function):
1.  **Update `qcode`**: meaningful changes often start here. Ensure the new feature can be represented in the `QCode` struct (`core/internal/qcode/qcode.go`).
2.  **Update `psql`**: Implement the SQL generation logic in `core/internal/psql/query.go` (or `mutate.go` for writes).
3.  **Tests**: Add a test case in `core/internal/psql/tests`. These tests compare the generated SQL against an expected string.
4.  **Dialect Compatibility**: If the feature syntax varies by database (Postgres vs MySQL):
    -   Add a method to the `Dialect` interface in `core/internal/dialect`.
    -   Implement it in `postgres.go` and `mysql.go`.
    -   Return an error from the implementation if the feature is not supported by that dialect.
    -   **DO NOT** use `if dialect == ...` checks in the shared `psql` logic.

### 2. MCP Maintenance

Keep language guidance in Core. Update `core/internal/catalog/language.go` with syntax, limits, and examples. Update `core/whereop` when adding a filter operator or changing its type support.

Explain reusable data operations in `core/DATA_OPERATIONS.md`. Core embeds that file in the `help:data_operations` catalog card. The data worker reads the catalog and runs GraphQL through its internal Go runtime. It does not need public MCP tools.

The public MCP endpoint offers only `ask_graphjin_agent`. Send a plain-language goal in `instruction` and optional conversation context. Keep GraphQL documents, catalog guides and data tools out of MCP instructions, schemas and registration, even on upgraded servers. The lead delegates to the internal worker. CLI data commands use the regular account API and its credentials. Only the isolated external-agent evaluation harness may register direct tools for grading.

Test both discovery and direct calls against the public transport with `TestMCPLeadOnly` and `TestMCPModernAxDiscoveryAndCacheMetadata`. Calling a Go handler directly bypasses registration.

#### Give workers access through the catalog first

When the lead needs to answer a new kind of question, check what its existing data worker can discover and query through the GraphJin catalog. Prefer an authorized table, view or read-only managed system root. Add a custom tool only when the existing query path cannot express the operation or enforce its guarantees. Document that gap.

- Expose the fewest fields needed to answer the question. For example, expose a permission event's time, action and authorized participants. Keep private store tables, comments, request bodies and results out of the catalog.
- Use the authenticated caller's current account, membership and permissions for discovery and execution. Enforce row and column restrictions in Core or the managed handler on every read. Worker filters can only narrow that scope. A prompt, a hidden catalog entry or a worker-supplied ID is never authorization.
- Keep read-only projections free of mutation handlers. Apply the same privacy rules to caches, shared conversations, background work and replay.
- For a private answer, check where the lead can send it next. Enforce restrictions when a tool runs, including a second call in the same model step. Restore private replies only on an authorized follow-up. Test an unrelated request in the same conversation.
- Test what the worker can discover and actually read across roles and accounts, including after access is removed. Check that broader filters, direct queries and mutations cannot bypass the boundary.

See [permission history](serv/permission_history.go) and [its worker tests](serv/permission_history_test.go). For a managed query outside normal schema discovery, add a `core.CatalogReadView` to the authorized caller's catalog build options. Include a runnable example and explain any limits on what the records prove.

### 3. Source Capability Maintenance

When adding a new `sources[].capabilities` key, add it first to the central registry in `core/sourcecap`. Do not introduce ad hoc capability strings in catalog, security, MCP, or source-default code.

GraphJin-owned system and workflow capabilities are not source capabilities. Add those to `core/featurecap` and enforce them through the centralized system-root policy.

-   **What the registry owns**: canonical source kinds, capability keys, mode defaults, action, severity, enforcement type, read-only behavior, summaries, recommendations, and examples.
-   **What subsystems own**: actual runtime enforcement hooks for their surface (for example CodeSQL, filesystem read-only, control-plane tables, or MCP tools).
-   **Tests**: registry, catalog, security, config validation, and permission tests must pass. If a capability is not runtime-enforced yet, mark it as `config_audit`.

### 4. Modifying Schema Discovery
If you need to change how GraphJin discovers tables or relationships:
-   Focus on `core/internal/sdata/schema.go` and `tables.go`.
-   Modifications here affect the graph used for query planning.

### 5. Error Handling
-   Use standard Go error wrapping (`fmt.Errorf("%w", err)`).
-   Fail fast during initialization (`NewGraphJin`).
-   During query execution, return meaningful error messages that help the user debug their GraphQL query.

### 6. Performance
-   **Zero Allocation**: Strive for zero-allocation in the hot path (`GraphQL` execution).
-   **Pre-computation**: Do heavy lifting (schema analysis and compiler initialization) at initialization time, not request time.

### 7. Configuration
-   **Version 4** uses the installation database for service configuration. Use `deeporg config export` and `deeporg config apply` for versioned changes. The CLI accepts settings on standard input.
-   **Source declarations** belong in `sources`. Go callers supply `core.Config.Sources`. The compiler derives `Resolved` from those declarations.
-   **Dynamic queries** run with the caller’s current user, account and permissions. Explicitly saved artifacts belong to the installation database. See [Embedding the Go compiler](docs/GO.md).

### 8. Identity and Permissions

Read the [identity and permissions implementation guide](docs/IDENTITY.md) before modifying authentication, APIs, source access, Inbox, reviews, or background work. It maps the trusted entry points and explains which identifiers belong in storage, request paths and database rules.

-   **Work scope** uses the selected account and immutable membership grant. Use `workAccountID`, `artifactUserID` and the shared authorization helpers. Preserve numeric IDs as decimal strings at the HTTP boundary.
-   **Data scope** intersects the installation-admin source ceiling, the member’s access label when required, and the compiler’s source and role policies. Run both execution and discovery with the scoped context. Account-admin label permissions and team review or publishing rights use distinct checks.
-   **Access edits** use one account revision and one transaction for the batch and its audit comment. Keep the permission tables private. Load account and membership grants by ID and assemble compiler policy from the versioned rule rows.
-   **Shared and background work** must revalidate the relevant grants at use. Use the existing Inbox, thread, recipient, review and owner-context infrastructure. Test cross-account access and removal followed by re-enrollment.

### 9. Installation store migrations and queries

-   **Define installation tables with the fluent Go builder** in `serv/internal/storeschema`. Register each group in `schema.go`. Use `core/ddl` for columns, keys, indexes and dialect overrides. Migrations, private GraphQL compilation and typed columns share these definitions. Keep file-based `.ddl` support for external applications and demos.
-   **Apply installation changes through `migrateStore`** in `serv/store_ddl.go`. Register versioned backfills in `storeMigration` with a new migration ID. Preserve existing IDs and checksums. Keep upgrades additive and scoped to the named store tables. Preserve existing rows and indexes. Never run a destructive diff over a shared source or maintain parallel handwritten dialect DDL.
-   **Regenerate typed columns** with `go generate ./serv/store_graphql.go` after a schema change. Include `serv/internal/storecols/columns_gen.go` with the change and check it with `go test ./serv/internal/storecols`.
-   **Build store reads and writes with the fluent API.** Start with the existing domain helpers, `storeTable`, `storeQuery`, `internalStoreRows` and `insertStoreRow`. Use `withStoreTx` to join an existing transaction. Keep private tables out of public discovery and preserve account, membership and owner checks.
-   **Use the private compiler only for trusted service operations** such as bootstrap, typed scans, conditional writes and transactional receipts. Use generated columns with `gql.From` or `gql.Rows`. Build fixed documents at package initialization with `mustStoreDocument` or `mustStoreRows`. For variable batch sizes call `Build` and handle errors. Pass the document to `storeStatement`, `st.statement` or `d.statement`. Keep handwritten GraphQL and user documents out of this path. See [store operations](docs/STORE.md).
-   **Keep values and scope explicit.** Bind `$v1`, `$v2` and so on in execution order and pass the caller’s connection or transaction. Guard updates and deletes with a filter. Reserve `DeleteAll` for rebuilding the SQLite metadata mirror. Check affected rows for atomic claims. Use `configRowsAtVersion` for revision-bound reads and poll only `configGetVersion`.
-   **Use Core for versioned store edits.** Match the key, scope and expected revision, and advance the revision in the same update. Use `StoreStatement.ExecRevision` inside the transaction or `internalStoreRevision` for autocommit. Map `core.ErrRevisionConflict` to the domain's stale-edit error. Propagate driver errors. Retry SQLite contention only at the transaction boundary.
-   **Limit driver SQL to infrastructure** such as schema inspection, compiler-generated DDL, connection setup, advisory locks and transaction recovery. Extend the compiler for new data operations. Keep the boundary covered in `serv/control_store_sql_gate_test.go`.
-   **Test fresh installs and upgrades** with existing data and repeated startup. Run the [upgrade and recovery matrix](docs/STORE.md#reproducing-migration-recovery-checks) on SQLite, PostgreSQL, MySQL and MariaDB when changing shared DDL. Exercise rollback and restart recovery for transactional work.

## Model selection for live agent work

Use OpenAI Luna (`gpt-6-luna`) or a newer model for live agent tests, demos, evaluations and usability trials, including the Permissions Agent. Prefer the repository's Luna configuration. Check the actual provider and model before reporting results. Do not use GPT-4.1 or its variants, including as a fallback or comparison arm, unless the user explicitly requests that model. If Luna is unavailable, use a verified newer model or report the blocker. Preserve explicit user selections and keep recorded historical results labeled with the model that produced them.

Use AxGen through the existing Ax client factory and typed decision fields for selection, ranking and classification. Keep decision models optional and independent of the lead. Use `agent.selection` to configure the Ax profile, model and credential variable. Do not call a decision provider directly, import its SDK, branch on its name or hardcode it in live evaluations. Provider-specific examples and scripted transport fixtures can demonstrate interoperability. A model may suggest a lookup or rank options. The service verifies access and people confirm changes.

## Testing Guidelines

### Coverage across domains

When changing a shared capability, exercise it in contrasting domains. Vary the vocabulary, data shape, units and rules that matter to the task. For example, test the same comparison logic against a roasting schedule with a capacity limit and a ledger reconciliation with a balance constraint. Check the outcome and any prohibited side effects.

For agent changes, test ordinary requests without tool names. Check guide discovery and successful execution separately. Use the [demo suites](examples/) where they cover the task. Report which domains and workflows were actually tested. The SaaS accuracy benchmark measures one domain. Database compatibility and consistency across repeated runs are separate results.

Run the [cross-domain checks](docs/SCENARIOS.md#comparisons-across-domains) for worker guide discovery, Core comparisons and recommendation grading. The optional Luna worker evaluations start with verified rows and saved metric revisions. The [live lead evaluations](docs/SCENARIOS.md#live-lead-verification) use fresh private threads and ordinary questions without those inputs. Test [specialist follow-ups](docs/THREAD-TASKS.md#following-up-with-a-specialist) across parallel reads, private inspections, closed handles and revoked access.

### 1. Running Tests
-   **Requirement**: Docker must be running.
-   **Command**: `make test`
-   **Note**: This command runs integration tests that require a real database connection.
-   **Mechanism**: The tests will automatically spin up a Postgres container.
-   **Time**: First run may take a moment to pull images; subsequent runs are faster but still involve container startup overhead.

### 2. Running Specific Tests
To avoid running the entire suite (which can be slow):
-   **Single Integration Test**: Use the `-run` flag with the test function name.
    ```bash
    go test -v -run Example_queryWithJsonColumn ./tests
    ```
-   **Package Level Unit Tests**: Run tests for a specific package (e.g., SQL generation).
    ```bash
    go test -v ./core/internal/psql
    ```

### 3. Adding New Tests
-   **Regression/Feature Tests**: Add a new `Example_` function in `tests/query_test.go` or a new file in `tests/`.
-   **Database Changes**: If your test requires new schema elements, update `tests/postgres.sql`.
-   **Output Verification**: Use the `// Output:` comment at the end of your example function. The test runner checks stdout against this comment.

### 4. Fuzz Testing
-   **Security-critical components**: Use Go's built-in fuzz testing (`go test -fuzz=FuzzName`) for parsers and input validation.
-   **Focus areas**: GraphQL lexer/parser, JSON processing, SQL generation edge cases.

## Demo Smoke Suites (`examples/*/scripts/smoke.sh`)

Each vertical demo (coffee-roastery, saas-ops, pcb-fab, corrugated-plant, …) ships a black-box smoke suite that runs against a live demo server. These are contract checks over HTTP/MCP, not Go tests — start the server first:

```bash
deeporg serve --demo --path examples/coffee-roastery
examples/coffee-roastery/scripts/smoke.sh              # base checks
examples/coffee-roastery/scripts/smoke.sh --agent-eval # + open-ended agent evals
```

Flags: `--agent` (require agent checks), `--agent-eval` (stricter model-driven evals), `--no-agent`, `--deep` (waits for real background sweeps), `--model-resolution`, `--url URL`.

### 1. Where code goes

-   **Domain checks** (this demo's tables, saved queries, workflows) go in the demo's own `scripts/smoke.sh`.
-   **Reusable capability suites** (`run_watch_lifecycle_suite`, `run_refusal_suite`, …) go in `examples/lib/smoke-common.sh` and are parameterized by table/prompt so every demo can call them.
-   The shared lib provides: `graphql <label> <query>`, `mcp_tool ask_graphjin_agent <json-args>`, `cli_data <name> <json-args>`, `post_json`, `run_agent_rest_prompt`, `assert_jq <file> <jq-expr> <message>`, `assert_jq_args`, `log`/`pass`/`fail`, and identity helpers (`graphql_as_identity`, `build_auth_args_for_identity`) that sign a demo JWT for each test identity.

### 2. Capability contract comments

Every suite function carries a header comment naming what it proves:

```bash
# Capability: TASK-VERIFY-NOW
# Contract: Closing with a passing saved-query proof closes the task ...
# Deeper coverage: TestTaskImmediateVerificationPassAndFail.
run_task_control_plane_suite() { ... }
```

`scripts/check-capability-smokes.sh` enforces that these IDs exist and map to suites — add the ID there when introducing a new capability. `Deeper coverage:` names the Go tests that own the fine-grained cases; the smoke proves the wiring end to end.

### 3. State hygiene (non-negotiable)

Smoke suites run against a **persistent, reused** demo state (`<path>/demo`). Anything you leak is still there months later, and catalog pollution directly degrades the agent: one leaked-state instance carried 108 `smoke_route_*` subscription entries against 3 real saved queries, which broke agent discovery outright.

-   **Unique names**: every created resource uses a `smoke_` prefix plus a `$(date +%s)_$$` suffix.
-   **Track and clean**: append created IDs to suite-level arrays and delete them in `smoke_extra_cleanup` (invoked by the shared EXIT trap). Cleanup must be idempotent — suffix every delete with `|| true`.
-   **Known leak**: inserting a `gj_watch` registers its named subscription as a `gj_artifacts` row with `kind: "saved_query"` that currently outlives the watch. Until watch deletion cascades, cleanup must also delete that artifact by name.
-   **Check-backs**: a routine runs on the lead, which can schedule a follow-up in any run: a one-time `gj_watch` named `followup_<thread>_…` that fires up to 30 days later. `routine_cleanup` deletes them for every thread in `SMOKE_ROUTINE_THREADS`, so a suite that runs a routine must track its thread there.
-   **Owner scoping**: `gj_artifacts`, `gj_watch`, and `gj_task` rows are owner-scoped — delete them under the same identity that created them; an admin bulk-delete will silently skip other owners' rows.
-   **Reset**: interrupted runs leak by design. To reset a demo completely, stop the server and delete `<path>/demo`; a fresh provision also clears the `<path>/.graphjin` control-plane store (artifacts, watches, tasks) — on older builds delete that directory yourself, or stale saved queries survive the reset.

### 4. Agent evals (`--agent-eval`)

-   **Assert outcomes, not tool presence.** "The agent called `query_catalog`" is procedure; the eval must check the conclusion: real seeded values quoted in the answer, a verdict actually stated, and negative patterns excluding the known failure shapes (schema-blaming, "cannot determine", invented columns). Pin an exact verdict or figure only when one is unambiguously derivable from the seed — if the prompt's scope is genuinely open (orders alone vs orders plus subscriptions), several verdicts are defensible and pinning one makes the eval reject correct answers. Route the calculation through a workflow before pinning its result.
-   **Natural language first.** At least one eval per demo uses the PROMPTS.md wording verbatim with zero tool coaching — that is what users type, and tool-prescriptive prompts hide real failures.
-   **Absorb variance, not wrongness.** Model-driven evals may retry (2 attempts); an assertion that a wrong conclusion could pass on retry is a broken eval.
-   **Live model selection.** Set `GJ_AGENT_PROVIDER=openai`, `GJ_AGENT_MODEL=gpt-6-luna` and `GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY` for Luna. Use the same model for comparable baseline and candidate runs.

### 5. Data-accuracy eval loop (`scripts/agent-data-eval.sh`)

The smoke `--agent-eval` suites are wiring checks; the data-accuracy loop is the scored harness for improving the agent's *answers*. It boots the saas-ops demo with `GJ_DEFAULT_LIMIT=10` (so truncated-page aggregation is reproducible), runs `agent/testdata/data_eval_cases.json` through `agent/cmd/skill-eval`, and scores every case on three dimensions:

1.  **Ground truth** — the answer must match a runtime oracle: a trusted DB-side-aggregate GraphQL query executed against the same server's `/api/v1/graphql`, so date-relative seeds and `data_anchor` shifting never desync ground truth.
2.  **Method** — the executed queries (read from the response action trail) must show the *database* computed the result (`sum_*`/`count_*`/`order_by` on aggregates). This catches right-number-wrong-method runs that sum a row page client-side on a table small enough to get away with it. The principle under test: **the model plans, the engine computes.**
3.  **Efficiency** — advisory per-case budgets on actor turns and tokens; exceeding one feeds the `runaway` failure bucket, never a hard gate.

Failed runs are auto-classified (`client_side_aggregation`, `stale_anchor`, `wrong_window`, `ranking_method`, `truncated_finalize`, `runaway`, …) so a report reads as a diagnosis. Per-case verdicts are majority-of-repeats with a separate consistency score, so single-sample flake is absorbed without hiding real wrongness.

The loop:

```sh
make agent-data-eval-baseline                      # before a change
# ...land the prompt/guardrail change...
make agent-data-eval BASELINE=.graphjin-evals/<report>.json   # exits 2 on gate failure
make agent-data-eval-trend                         # recall history across iterations
```

The candidate phase gates as a **ratchet**: ground-truth recall and method recall must not regress vs the baseline (method is the leading indicator — it can improve before answers do). The 0.90 ground-truth target is a warning until reached, so below-target candidates that improve still land during the climb. Use `--weak-arm <model>` only for an explicitly requested advisory comparison. That run never gates the result.

`--corpus lead` scores the **lead** instead (`agent/testdata/lead_eval_cases.json`, ledger `.graphjin-evals/lead`). A bare question reaches only the worker, so every lead case runs as a console thread turn: a fresh thread, its `turns` replayed for real history, then the scored prompt, then the thread deleted. Multi-part cases list `parts`, each with its own oracle and method rule, and pass only when every part matches; the report adds `part_recall`, median latency/tokens and `median_delegations`, with each run's `delegated_questions` so a miss can be pinned on the lead's question or the worker's answer. Compare lead reports only with lead reports. Corpus rules live in `agent/cmd/skill-eval/lead_corpus_test.go`, which decodes with the runner's own types.

Authoring rules for new cases (enforced by `agent/data_eval_corpus_test.go`): prompts are natural language with zero tool coaching; oracles are pure aggregates or `limit: 1` group-bys only (pure aggregate roots self-set no-limit, keeping oracles immune to the low boot limit); tolerance stays within 1–5% and only for genuinely fractional values; ranking cases must require `order_by` in their method rule. When a field report arrives (an external eval, a user complaint), convert each failure into a corpus case in the matching group — that is how feedback accumulates instead of evaporating. Answers people mark wrong in the console arrive as feedback artifacts: `GET /api/v1/agent/feedback?format=corpus` (an admin reads everyone's) returns them as draft lead-corpus cases with the real conversation and the person's correction. A draft has no oracle; write the database query that proves the right answer before moving it into `agent/testdata/lead_eval_cases.json` (each draft's `observed.queries` are what the agent ran). Questions nobody marked wrong are mined automatically: `GET /api/v1/agent/experience` (admin only) keeps each question to the data agent whose query computes one figure, re-runs it as the person who asked, and drops it unless the stored answer passes; `deeporg eval mine` verifies the cases and writes `eval/mined.yml` (`agent/eval/mine.go`, drop reasons counted in the summary). Confirmed (thumbs-up, one-question turn) and incumbent (never rated) tests are reported apart under `by_family` and must never be summed.

## Console and website UI

Read the [DeepORG design guide](docs/DESIGN-SYSTEM.md) before changing the console or website. It covers shared styles, navigation, responsive layouts, controls and verification. In `serv/web`, reuse the components in `src/components/ui`, including `Select` for dropdowns. Rebuild and include the embedded console assets with UI changes.

## Website Copy Voice (`website/**`)

Write the site the way you would explain the product to someone across a table. Read each line aloud. If nobody would say it, rewrite it.

-   **Full sentences, plain words.** No clipped fragments ("Ask it. Let it act."), no slogans, no "X, not Y" flourishes, no bare lists of verbs.
-   **A heading says what its section is about.** A reader who sees only the heading should know what the section tells them.
-   **Write for a newcomer.** Do not use a word the page has not given them (ledger, oracle, standing question, fires, rehearsed, graded episodes). If a term is needed, say what it means in the same sentence.
-   **Do not answer an objection the reader does not have.** "Nothing to rebuild" and "No tools to build" in a headline mean nothing to someone who never expected to rebuild or to build tools. Say what the product is and does.
-   **Prefer the everyday verb.** checks (not marks or grades), tries out (not rehearses), tells you (not speaks up), your approval (not "your yes"), uses (not draws on).
-   **Say only what is true today, and name the limit.** "There is no Slack app yet" beats a claim the product cannot back. Verify a capability in the code before writing it.
-   **One product name.** DeepORG, or "the engine" for the compiler underneath. GraphJin appears only in "formerly GraphJin" notes.
-   **The homepage hero is for newcomers.** It says what the product is. No benchmark counts or insider statistics there.
-   **Homepage sections stay short.** Detail goes on the deeper page the section links to.

| Instead of | Write |
| :--- | :--- |
| No tool for each question. One compiler for all of them. | The agent writes a query. Your database runs it. |
| Ask it. Let it act. Leave it watching. | It answers questions, makes changes and keeps watch. |
| Three more reasons it holds up in a real company. | Why you can trust it with real data. |
| The model made up an answer. The ledger caught it. | A made-up answer is blocked. |
| A fluent, confident, wrong answer earns nothing. | An answer that sounds right but is wrong still fails. |
| When its question fires, the agent looks into it. | A routine is a job you give it to repeat, such as checking every morning for tickets nobody has answered. |

`website/scripts/check-site.mjs` pins much of the copy. When you change a line, move its assertion in the same commit, then run `npm run build && npm run check` in `website/`.

## Key constraints
-   **Do not use ORMs** internally.
-   **Do not use reflection** in the hot path.
-   **Keep `core/api.go` stable**.
### 4. Shared Code Stability
-   **Critical**: When modifying shared code (e.g., `query.go`, `columns.go`), you **MUST** verify that existing dialects (Postgres, MySQL, SQLite) are not broken.
-   **Regression Testing**: Always run the full test suite or relevant dialect-specific tests before committing changes to shared logic.
-   **Isolation**: If a new feature or dialect requires different behavior, prefer using `if dialect == ...` blocks or interface methods over changing the common logic that other dialects rely on.

## Adding New Database Dialects

When adding support for a new database (e.g., Oracle, SQL Server), follow these guidelines to ensure consistency and correctness.

### 1. SQL Standards & Undefined Behavior

**Result ordering is undefined without ORDER BY in all SQL databases.**

-   **Do NOT add implicit ordering**: Never add automatic `ORDER BY` to queries that don't specify one, even if it would make behavior "match" another database.
-   **Why**: Adding implicit ordering causes performance overhead (unnecessary sorts), violates SQL standards, and creates unexpected behavior for users.
-   **PostgreSQL's "consistent" ordering is a myth**: Tests that pass on PostgreSQL without explicit ordering are relying on undefined implementation behavior, not guaranteed semantics. These tests are buggy.

### 2. Test Determinism

When tests fail on a new database due to different row ordering:

-   **Fix the test, not the database layer**: Add explicit `order_by: { id: asc }` (or appropriate column) to the GraphQL query.
-   **Tests must be deterministic**: Any test that checks specific result ordering must specify that ordering explicitly.
-   **Pattern for ordering fix**:
    ```go
    // BAD - relies on undefined ordering
    gql := `query { products(limit: 2) { id name } }`

    // GOOD - explicit ordering
    gql := `query { products(limit: 2, order_by: { id: asc }) { id name } }`
    ```

### 3. Dialect Implementation Checklist

When implementing a new dialect, handle these common differences:

| Feature | PostgreSQL | MySQL | SQLite | Oracle | MSSQL | MongoDB |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Row limiting | `LIMIT n` | `LIMIT n` | `LIMIT n` | `FETCH FIRST n ROWS ONLY` | `FETCH NEXT n ROWS ONLY` | `$limit` stage |
| Offset | `OFFSET n` | `OFFSET n` | `OFFSET n` | `OFFSET n ROWS` | `OFFSET n ROWS` | `$skip` stage |
| Boolean type | Native `boolean` | `TINYINT(1)` | `INTEGER` | `NUMBER(1)` - needs JSON conversion | `BIT` (0/1) | Native boolean |
| Recursive CTE | `WITH RECURSIVE` | `WITH RECURSIVE` | `WITH RECURSIVE` | `WITH` (no RECURSIVE keyword) | `WITH` (no RECURSIVE keyword) | `$graphLookup` |
| JSON aggregation | `json_agg()` | `JSON_ARRAYAGG()` | `json_group_array()` | `JSON_ARRAYAGG()` | `STRING_AGG()` + `FOR JSON PATH` | Native (documents) |
| Identifier quoting | `"name"` | `` `name` `` | `"name"` | `"NAME"` (case-sensitive) | `[name]` | N/A (JSON keys) |
| Relationships | SQL `JOIN` | SQL `JOIN` | SQL `JOIN` | SQL `JOIN` | SQL `JOIN` | `$lookup` stage |

### 4. Function Return Type Handling

Some databases don't have native types that map cleanly to JSON:

-   **Oracle booleans**: Oracle functions return `NUMBER` (0/1), not boolean. Configure function return types in the GraphJin config:
    ```go
    conf.Functions = []core.Function{{Name: "is_active", ReturnType: "boolean"}}
    ```
-   The SQL compiler will wrap these with appropriate CASE/FORMAT JSON logic.

### 5. Feature Skip Patterns

When a feature genuinely isn't supported by a database:

-   **Skip with clear documentation**:
    ```go
    // Skip for Oracle: recursive CTE identifier handling not yet supported
    if dbType == "oracle" {
        fmt.Println(`{"expected":"output"}`)
        return
    }
    ```
-   **Combine related skips**: If multiple databases share the same limitation, combine them:
    ```go
    // Skip for MySQL/SQLite: PostgreSQL array column syntax not supported
    if dbType == "mysql" || dbType == "sqlite" {
        fmt.Println(`{"expected":"output"}`)
        return
    }
    ```
-   **Prefer fixing over skipping**: Only skip when the feature truly cannot be supported. If it's just a syntax difference, implement it in the dialect.

### 6. Running Dialect-Specific Tests

Each dialect has its own test script:

```bash
./scripts/test-postgres.sh  # PostgreSQL tests
./scripts/test-mysql.sh     # MySQL tests
./scripts/test-sqlite.sh    # SQLite tests
./scripts/test-oracle.sh    # Oracle tests
./scripts/test-mssql.sh     # MSSQL tests
./scripts/test-mongo.sh     # MongoDB tests
```

**Always run all dialect tests** before merging changes to shared code.

### 7. Subscription Cursor Prefix (Common Pitfall)

Cursor prefixes must use `ctx.GetSecPrefix()` (the dynamic timestamp-based prefix like `gj-65a8b3c0:`). Hardcoding `"gj-"` will cause subscriptions to hang because `firstCursorValue()` in `core/crypt.go` won't recognize the cursor. Always test with `Example_subscriptionWithCursor`.

## MongoDB Implementation

MongoDB is fundamentally different from SQL databases. Instead of generating SQL, GraphJin generates a **JSON DSL** that the custom MongoDB driver (`mongodriver/`) translates into aggregation pipelines.

### Architecture Differences

| Aspect | SQL Databases | MongoDB |
| :--- | :--- | :--- |
| Query output | SQL string | JSON DSL structure |
| Relationships | `JOIN` clauses | `$lookup` pipeline stages |
| Filtering | `WHERE` clause | `$match` pipeline stage |
| Ordering | `ORDER BY` | `$sort` pipeline stage |
| Field selection | `SELECT` columns | `$project` pipeline stage |
| Mutations | `INSERT`/`UPDATE`/`DELETE` | `insertOne`/`updateOne`/`deleteOne` |

### Key Files for MongoDB

| File | Purpose |
| :--- | :--- |
| `core/internal/dialect/mongodb.go` | Main dialect implementation. Generates JSON DSL from QCode. |
| `mongodriver/driver.go` | database/sql-compatible driver registration and connection handling. |
| `mongodriver/conn.go` | Connection implementation that executes JSON DSL against MongoDB. |
| `mongodriver/pipeline.go` | Translates JSON DSL to MongoDB aggregation pipeline and handles result transformation. |
| `mongodriver/query.go` | Parses JSON DSL and handles parameter substitution. |

### JSON DSL Format

The MongoDB dialect generates JSON structures like:

```json
{
  "operation": "aggregate",
  "collection": "users",
  "field_name": "users",
  "pipeline": [
    {"$match": {"_id": 1}},
    {"$project": {"_id": 0, "id": "$_id", "email": 1, "full_name": 1}}
  ]
}
```

For mutations:
```json
{
  "operation": "insertOne",
  "collection": "users",
  "raw_document": "$1",
  "return_pipeline": [...]
}
```

### MongoDB-Specific Considerations

1. **ID Translation**: GraphQL uses `id`, MongoDB uses `_id`. The dialect and driver handle this translation.

2. **Relationship Lookups**: Use `$lookup` with pipelines for field selection and filtering:
   ```json
   {"$lookup": {
     "from": "products",
     "let": {"userId": "$_id"},
     "pipeline": [{"$match": {"$expr": {"$eq": ["$owner_id", "$$userId"]}}}],
     "as": "products"
   }}
   ```

3. **Array Columns**: For array-based relationships (e.g., `category_ids: [1,2,3]`), use `$in` instead of `$eq`:
   ```json
   {"$match": {"$expr": {"$in": ["$_id", "$$categoryIds"]}}}
   ```

4. **JSON Virtual Tables (RelEmbedded)**: For embedded JSON arrays queried as virtual tables, use `$unwind` + `$lookup` + `$group` pattern instead of simple `$lookup`.

5. **Parameter Substitution**: Parameters are placeholders (`$1`, `$2`) in the JSON DSL. The driver's `SubstituteParams()` resolves them at runtime.

6. **Mutations with variables**: Use `raw_document` with parameter placeholder for runtime substitution, not compile-time embedding. This ensures cached queries work correctly with different request data.

### MongoDB Feature Support Status

| Feature | Status | Notes |
| :--- | :--- | :--- |
| Basic queries | ✅ Supported | Field selection, filtering, ordering, limits |
| Relationships | ✅ Supported | Via `$lookup` with pipeline |
| Array column joins | ✅ Supported | Uses `$in` for matching |
| Related-table filters | ✅ Supported | A filter on the referenced key reads the FK column; a filter on the related rows' own columns runs a `$lookup` before `$match` (queries only, one hop) |
| JSON virtual tables | ✅ Supported | Uses `$unwind`/`$lookup`/`$group` pattern |
| Mutations (insert/update/delete) | ✅ Supported | With `raw_document` for runtime binding |
| Subscriptions | ✅ Supported | Uses polling (change streams possible future enhancement) |
| Aggregation functions | ❌ Not yet | `count`, `sum`, `avg`, etc. |
| `iregex` | ❌ Different | MongoDB uses `$regex`, needs mapping |
| Custom functions | ❌ Not yet | Database functions not supported |

### Testing MongoDB Changes

```bash
# Run all MongoDB tests
./scripts/test-mongo.sh

# Run specific test
./scripts/test-mongo.sh -run "TestQueryWithJsonColumn"
```

**Important**: MongoDB tests require Docker. The test script starts a MongoDB container automatically.
