# What DeepORG should know at the start of a run

See [Operating context](../OPERATING-CONTEXT.md) for the implementation and configuration guide.

**Proposal.** Give the lead and its workers a small, typed set of facts about
the current run. Let them look up details when a question needs them. Show
people where an assumption came from and where to correct it.

Consider “How much did we collect yesterday?” A colleague needs to know
when the business day ended, what counts as a collection, and how to read
the stored amounts. Those answers can come from three different places.
The account sets the reporting calendar, Finance publishes the metric,
and the payments source describes the money. A person can prefer French
formatting without changing any of them.

## Who controls each fact

| Owner | Examples | How DeepORG uses it |
| --- | --- | --- |
| Service | Instant, local date, weekday, UTC offset, scheduled occurrence | Derive from one clock reading or the scheduled occurrence. Nobody has to maintain today's date. |
| Installation admin in Setup | Default time zone and locale, source field definitions | Supply defaults for new or unconfigured accounts. Describe a field at its source when the schema leaves its meaning implicit. |
| Account admin | Reporting zone, week start, fiscal calendar, preferred reporting currency, default units | Define how this business reports. A reporting currency is a conversion target only. |
| Member in Preferences | Language, locale, personal time zone, preferred display units | Apply to personal requests and presentation. Scope preferences to the current membership. |
| Source or approved definition | Currency per payment, grams per bag, site calendar, definition of MRR | Read under the caller's permissions. Keep changing values in the source and calculations in the metric or workflow. |

Resolve each field by purpose. “Remind me tomorrow at nine” uses the person's
zone, then the account zone, installation zone and finally UTC. “Yesterday's
sales” uses the reporting zone, then installation zone and UTC. “Yesterday's
sales in Tokyo time” asks for a different cut for this turn. Label that cut.
Keep published periods and existing schedules intact. Ask when the choice
materially changes an action and the intent is unclear.

Memories can help recall that someone likes a short summary. A bot can have
standing instructions. Neither can declare the currency of a payment or
change the fiscal calendar. “Remember that our fiscal year starts in July”
can lead to a suggested settings change with an identified owner. Only an
authorized edit changes the setting.

## What reaches the model

Resolve context once after account and membership selection. Keep the
snapshot separate from caller-supplied attachments. Expose structured data
as a run input outside the reusable instruction prefix.

For example, at the same instant a New York business has started Monday
while a colleague in Los Angeles is still on Sunday. The lead could receive
the following input.

```json
{
  "as_of": "2026-03-09T04:30:00Z",
  "reporting": {
    "zone": "America/New_York",
    "local": "2026-03-09T00:30:00-04:00",
    "weekday": "Monday",
    "week_start": "Monday",
    "currency_target": "USD"
  },
  "personal": {
    "zone": "America/Los_Angeles",
    "local": "2026-03-08T21:30:00-07:00",
    "weekday": "Sunday",
    "locale": "en-US"
  }
}
```

- **Lead** gets both calendars, presentation preferences and any explicit
  scope for the turn. It can answer a clock question directly.
- **Workers** get the same instant, reporting calendar and the relevant
  requested period or units directly from the service. Pass a personal
  period when needed. Omit unrelated personal details, memories, history
  and bot instructions. A worker called directly gets the same resolution.
- **On demand**, offer a bounded `resolve_period` operation to both agents.
  It takes a named period and calendar, uses the run anchor, and returns
  a label, local dates and exact timestamp bounds. Return field units and
  currency bindings with existing authorized `query_catalog` details,
  including prepared details. Avoid a second lookup for every column.
- **Live data** such as holidays by site, shift rosters, rates and inventory
  stays behind governed queries or workflows. Add a typed operation when
  several callers need the same deterministic calculation. Keep arbitrary
  admin prose and unrestricted settings reads out of this interface.

For the example above, `resolve_period("yesterday", "reporting")` returns
Sunday March 8, from `2026-03-08T05:00:00Z` inclusive to
`2026-03-09T04:00:00Z` exclusive. That day lasted 23 hours. Bind those
bounds for an instant such as `payments.recorded_at`. Use the local date
for a date such as `invoices.due_at`. A timestamp without a zone needs a
declared storage convention. The last row's timestamp can reveal stale
data but cannot move “yesterday” back to a day with sales.

## How money and other quantities stay correct

Describe a measure by its fully qualified field, stored unit, scale and
either a fixed currency or a reference to its currency field. A source
owner can declare a fixed currency for an older database without changing
its tables. Verify the field types and references at discovery. A missing
or inaccessible binding must never expose a hidden field.

| Evidence for a payment | Safe answer or action |
| --- | --- |
| `12345` cents and a verified USD binding | Display USD 123.45 using exact decimal arithmetic. |
| `12345` cents alone, account reports in USD | Display 12,345 cents, currency unknown. |
| Currency varies by row | Group in the database by currency before summing. Keep missing codes separate and identify incomplete groups. |
| An explicit row contradicts a fixed declaration | Flag the conflict, preserve the observed code and withhold a combined total until resolved. |
| A single converted total is requested | Require an approved conversion rule with a rate source, applicable date and rounding. Otherwise return the separate totals. |

With row-level currency, a worker could request
`payments { currency sum_amount_cents }` with the resolved time filter.
A scalar saved metric must constrain the currency or establish a single
currency before it can return money. Never take the first group or attach
a code sampled from one row. If comparability is unknown, preserve raw
values and explain why a total is unavailable. Apply the same rule to
rankings, thresholds and writes. A preference for USD cannot make an
ambiguous refund safe.

Keep the value, unit, currency and supporting binding together through
execution, rendering and answer checks. A numeric match alone cannot
distinguish USD 100 from CAD 100. The same approach works for the
[roastery](../../examples/coffee-roastery/queries/daily_roast_context.graphql).
Ten bags could each weigh 250 g or 1 kg. Read `bag_size_g` per order before
combining weights. A preference for pounds only affects the final display.

## Where to implement it

1. In [the service](../../serv/agent_runtime.go), resolve the snapshot
   before metric shortcuts, lead calls and direct worker calls. Use a
   server-only field on [Request](../../agent/agent.go) tagged `json:"-"`.
   Pass the projection explicitly at delegation. Keep public `context`
   untrusted. Populate the legacy UTC date from the same instant during
   transition. Update both [lead inputs](../../agent/lead.go) and
   [worker aggregation guidance](../../agent/skills.go).
2. Persist the snapshot explicitly in private [chat inputs](../../serv/chat_journal.go)
   and the projection in [queued jobs](../../serv/chat_worker.go). Retries
   keep the original anchor and settings revisions. Recheck current
   [authority](../IDENTITY.md) on resume and every lookup. A new turn or
   scheduled occurrence resolves afresh. Keep the clock for authorization,
   leases and timeouts live. Reuse the [watch calendar math](../../serv/metric_watch.go)
   and preserve existing watch zones and Monday week starts by default.
3. Add typed bindings to visible catalog details. Enforce compatible units
   on the compiled selections, including aliases and filtered aggregates.
   Carry the binding revision into [metric definitions](../../serv/metric_definition.go)
   and invalidate incompatible saved checks. Replace the implicit dollar
   sign in [metric display](../../serv/metric_chat.go), dollar guidance in
   [routine delivery](../../serv/metric_work_run.go) and blanket conversion
   advice in [worker recovery](../../agent/runtime_handoff.go). Extend
   [figure checks](../../agent/figures.go) to match the unit as well as the number.
4. Use versioned installation settings for defaults and private, scoped
   [store records](../STORE.md) for account and membership edits. Validate
   values and audit shared changes. Show inherited values and their origin
   beside each setting. In **Sources queried**, show the period, zone and
   measure definition used. Keep personal preferences private and apply
   the existing sharing checks to any additional inputs.

## First release and acceptance checks

The first release includes fiscal periods and conversions between compatible
physical units. Foreign exchange requires a separate source of rates. Give
every new setting a type, owner, fallback, audience and test before adding it.

- Freeze the clock at the example instant. Compare the lead, parallel
  workers, a direct question, a queued retry across midnight and a scheduled
  report. Check actual query bounds on both daylight saving transitions.
- Run a single-currency case, an unlabelled cents case and a mixed USD/CAD
  case through chat, a saved metric and a watch. Check the database
  grouping and the final units. A scalar path must refuse mixed money.
- Switch accounts, remove and re-enroll the member, hide a currency field,
  and submit conflicting values through attachments and memory. Verify
  that private settings stay scoped and the answer never invents a code.
- Compare with the coffee example. Changing display preferences must leave
  the selected orders and computed weight unchanged.
