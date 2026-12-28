# Execution audits for DeepORG threads

Open **Sources queried** on a saved reply to see which sources the agent used during that run. Each query shows the tables, fields, aliases and whether results came from cache. The inspector also reports when the agent received earlier messages or additional context. It only requests the audit when the Sources tab is open.

Persistent threads record new runs by default. Set [`threads.disable_execution_audit`](../../CONFIG.md) to `true` to stop recording. Embedded Go callers opt in with [`core.WithExecutionAudit`](../GO.md#recording-query-dependencies). [Read-only thread sharing](shared-thread-access.md) requires complete audits and verified inputs. The creator must retain access to all sources. A recipient needs matching access unless the creator explicitly approves the text or a summary under the installation’s policy.

## What a record means

Consider two queries against the SQLite accounts and plans fixture.

```graphql
query Study {
  customers: accounts { id name tier: plan { label: name } }
}

query StudyFilter {
  customers: accounts(where: { plan: { name: { eq: "growth" } } }) {
    revenue: sum_mrr_cents
  }
}
```

| Query | Resolved table | How it was used |
| --- | --- | --- |
| 1 | `default.main.accounts` | Returned as `customers`. Joined on `plan_id`. |
| 1 | `default.main.plans` | Returned as `customers.tier`. `label` comes from `name`. |
| 2 | `default.main.accounts` | `customers.revenue` sums `mrr_cents`. |
| 2 | `default.main.plans` | The filter uses `plans.name`, even though the result contains no plans. |

The audit covers **logical dependencies of foreground operations dispatched or satisfied from cache**. A zero-row query counts. A child skipped because its parent key is null contributes no child dispatch. A repeated agent action that reuses an earlier tool result contributes no new core execution. An approval preview carries `dry_run`. A successful write statement can still be rolled back. A later approval outside the current agent run is separate.

The database can optimize away a join or read other tables inside a view, function or trigger. Those physical reads are outside this record. The audit cannot tell which facts the model used in its answer, or establish that another user can see the same rows.

## Inspecting a run

Use the thread ID and the stored assistant message's `run_id`.

```graphql
query RunSources($thread: String!, $run: String!) {
  gj_thread_run(where: {thread_id: {eq: $thread}, id: {eq: $run}}) {
    id status execution_audit
  }
}
```

The [managed thread handler](../../serv/threads_graphql.go) requires both equalities when selecting this field. It passes them down to the installation store, preserving account, owner and parent source checks. Existing thread lists, heartbeats and normal message loads omit the column. The [inspector](../../serv/web/src/pages/AgentChat.jsx) waits for settlement if the stream completes before the run update.

| State | Interpretation |
| --- | --- |
| Running or cancellation requested | The terminal snapshot is pending. |
| Terminal with a null audit | No usable audit. Examples include older runs, disabled capture, a lost lease, and changed installation configuration. |
| `coverage: "complete"` with `queries: []` | No new executions recorded in the monitored pipeline. Check `inputs` for earlier context. |
| `coverage: "partial"` | Some dependencies were opaque, exceeded the budget, or are unavailable under the viewer's current permissions. |

The version 1 document contains `inputs` and a list of `queries` in completion order. Each query contains its operation, optional delegation index and preview flag, outcome, and fragments. Each fragment groups table uses under a source. `direct` counts foreground attempts, `failed` counts the failed subset, and `cached` counts hits. Zero counts are omitted. Each table use carries a schema, resolved table, read or write mode, optional response path and columns. Aliases are display names. A configured alias masked by a response alias resolves to the underlying table and the response name.

## Implementation and cost controls

- [Core collection](../../core/execution_audit.go) reads the compiled QCode after dispatch. It shares [expression traversal](../../core/request_source_access.go) with source checks. Authorization can exit early or refuse a request before dispatch. It cannot by itself tell us which work ran. No second compile, SQL parse, row walk or catalog scan is needed. In the second example above, a separate `ExplainQuery` missed the filter-only dependency.
- [Parallel roots](../../core/database_join.go) collect separately and merge after the existing wait, retaining successful siblings on error. [Joined sources](../../core/execution_audit_join.go) share one description per child selector and count calls across parent rows. The recorder also covers managed handlers, NanoDB, filesystem and OpenAPI requests. Opaque remote bridges mark coverage partial.
- [Thread execution](../../serv/threads_run.go) attaches the collector after selecting the execution identity. It wraps the agent runner, excluding the monitor, internal store and settlement work. Prior run IDs come from history rows already fetched and retained for the turn. Input markers do not reconstruct data supplied by watches, reviews or earlier messages.
- [Storage](../../serv/thread_audit.go) bounds retained detail and caps the encoded snapshot at 32 KiB. It drops whole executions on overflow. The [terminal update](../../serv/threads.go) writes the snapshot alongside usage with the existing lease guard. A crash before settlement can lose it. The record excludes query text, variables, returned data, credentials and error messages. It stays out of agent prompts and stream events.
- [Read-time checks](../../core/execution_audit_visibility.go) use the current discovery role and exact source, schema, table and column bindings. The service suppresses a whole query when a dependency is unavailable, including paths that could reveal hidden names. Internal revisions and remote mount details stay private.

## Benchmarks

Local medians on Apple M1 Pro, Go 1.27.4, SQLite. Each core measurement includes the whole GraphQL call against one account and one plan with a static source scope. The cache benchmark uses a warm test provider. The thread benchmark runs three aliased orders queries and the actual terminal SQLite store update. It excludes run creation, model time, transport, and later inspection. Ten samples per mode, compared with `benchstat`.

| Work | Audit off | Audit on | Difference between medians | Additional allocations |
| --- | ---: | ---: | ---: | ---: |
| Simple query | 35.59 µs | 36.31 µs | +0.72 µs | 6 |
| Nested aliases | 63.61 µs | 65.15 µs | +1.54 µs | 11 |
| Aggregate with related filter | 58.42 µs | 59.50 µs | +1.08 µs | 10 |
| Cached fragment | 42.70 µs | 43.85 µs | +1.15 µs | 10 |
| Three queries and run settlement | 1.045 ms | 1.108 ms | +63 µs | 56 |

The nested timing difference was within sampling noise (p = 0.063). The other core medians increased by 1.85–2.71%. The three-query run increased by 6.0% and stored 740 bytes of audit JSON. This includes an extra 23.3 KiB of transient allocations across the three queries, encoding, and terminal mutation. Store timing was more variable than core timing. A first run of the same three-query scenario showed no statistically significant difference, so treat the storage numbers as local measurements.

I also compared the disabled path against a binary built before the implementation at `a5d73adce`, alternating the two binaries. The three uncached cases had identical allocation counts and showed no slowdown. Core collection on added less than 1 KiB per call in these fixtures. These measurements do not establish a bound for wider plans, remote services or other databases.

### Reproduce the comparison

```sh
go test ./core -run '^$' -bench '^BenchmarkExecutionAudit$' -benchmem -benchtime=300ms -count=10 > /tmp/core-audit.txt
go test ./serv -run '^$' -bench '^BenchmarkThreadExecutionAudit$' -benchmem -benchtime=150x -count=10 > /tmp/thread-audit.txt
benchstat -col /audit /tmp/core-audit.txt /tmp/thread-audit.txt
```

See the [core tests](../../core/execution_audit_test.go) and [thread tests](../../serv/thread_audit_test.go) for the exact fixtures and checks.

## Follow-up work

A thread overview can combine visible run records on demand and link each source to the corresponding turns. Preserve incomplete coverage across pages and older runs. Measure the cost before adding an index.

The [sharing flow](shared-thread-access.md) checks historical read scopes and canonical source bindings for each reply. The inspector omits those internal fields. The creator sees the first restriction and can explicitly approve specific text or a summary when policy permits. Sharing never changes who can query the underlying data.
