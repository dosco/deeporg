# Operating context

A run has one clock and a set of typed settings. DeepORG resolves them on
the server after selecting the account. A memory, conversation, bot
instruction or request attachment cannot change these settings.

## Configure a deployment

1. In **Setup → Operating context**, an installation admin sets defaults
   and describes numeric fields whose units or currencies are missing
   from the schema.
2. In **Operating context** in the user workspace, account admins can
   override the reporting calendar, display defaults and reporting currency.
3. Members can set their own time zone, locale and display units for this
   account. Clear a value to inherit it again. The page shows both local
   clocks as of the time the settings were loaded.

The default reporting calendar uses UTC, Monday as the first weekday,
January as the first fiscal month and Monday through Friday as working days.
The initial locale is en-US. Units stay as supplied and currency is
unspecified. Holidays are explicit dates. A personal time zone changes the
meaning of “today for me” while “today's sales” uses the reporting calendar.
A time zone stated in the question can specify a different period.

## Organization profile

Open **Operating context → Organization profile** in the user workspace.
Everyone in the selected account can read the profile. Account admins and
installation admins with access to the account can edit it. Include only
information that can be shared with all members and the model provider.

The summary covers name, description, industry, business model and who
you serve. A directory supplies the account name automatically. An admin
can copy the existing account description into a draft, review it and save
a version for members. Future edits to either description stay separate.

Use sections for products and services, teams, locations, terminology and
priorities. Each entry has a name and a description. For example, a
roaster might explain what its staff mean by “First light”.

```json
{
  "scope": "organization",
  "revision": 0,
  "values": {
    "industry": "Specialty coffee",
    "description": "We source green coffee and roast it in batches."
  },
  "sections": {
    "terminology": [
      {"name": "First light", "description": "The Kestrel Sourcing team."}
    ]
  }
}
```

The organization revision is independent of the reporting calendar.
Send the complete profile, omitting the name if the response includes
`account_name`. Empty values and sections clear the editable profile.
The response's `organization_fields` gives each text or list limit.
Names within a section must be unique. Entry names allow 80 characters
and descriptions allow 320. The encoded profile must fit in 16 KiB.

The lead and workers receive the summary, revision and available section
keys. Up to three entries named in the question accompany the summary.
Agents can read one section at a time with
`get_organization({section:"terminology"})`. Profile text provides
background information. Keep approvals, permissions, verified metric
formulas and source currency declarations in their dedicated controls.

Each scheduled run reads the current profile under its owner's account.
Delegations and retries keep that run's snapshot. The chat source view
identifies the profile by name and revision. It omits the detailed entries.

## Read and edit settings

Use GET or PATCH with the same authenticated session as the console.
For organization, account and personal settings use
`/api/v1/accounts/{account_id}/agent/context`, or `/api/v1/agent/context`
where the server can select the account. Installation admins use
`/api/v1/setup/context`. GET returns field definitions, editable scopes,
stored layers, value origins and an effective preview. The member response
omits installation measure declarations.

PATCH replaces one layer. Send its current revision and the complete set of
overrides for that layer. An empty values object restores inheritance.
A concurrent edit returns HTTP 409. Reload before merging your changes.
Private revisions are retained in the installation store. Preferences are
keyed to the membership grant, so rejoining starts with inherited values.

```json
{
  "scope": "account",
  "revision": 0,
  "values": {
    "zone": "America/New_York",
    "locale": "en-US",
    "units": "metric",
    "currency_target": "USD",
    "week_start": "Sunday",
    "fiscal_start": "April",
    "workdays": "Monday,Tuesday,Wednesday,Thursday,Friday",
    "holidays": "2026-12-25,2027-01-01"
  }
}
```

Installation edits also replace the complete measures list. Use the
database, schema, table and column names from your catalog. For example,
an installation with a multi-currency payments table can use this body.

```json
{
  "scope": "installation",
  "revision": 0,
  "values": {},
  "measures": [
    {
      "database": "app",
      "schema": "public",
      "table": "payments",
      "column": "paid_minor",
      "unit": "minor_units",
      "scale": 2,
      "currency_column": "payment_code"
    }
  ]
}
```

A scale of 2 means 100 stored units per major unit. Use a fixed
`"currency": "CAD"` only when the source guarantees that code for the
whole field. Omit both currency fields for physical quantities. The service
validates names and types against the catalog. Detail lookups apply the
current caller's source permissions. A saved calculation that depends on
a changed binding needs review before reuse.

## How the agents use it

The lead and a directly invoked data agent receive the instant, local
dates, weekdays, offsets, reporting calendar and member preferences.
A delegated worker receives the reporting context. The lead should resolve
personal periods before delegating. Queued turns resume with the original
snapshot. Scheduled runs use the scheduled occurrence and schedule zone,
even when delivery is late. Schedule cadence stays as configured.
The chat source view shows the reporting calendar for audited runs.

The following read-only functions are available to both agents.

- `resolve_period({period:"yesterday", calendar:"reporting"})` returns UTC
  timestamps and local dates with an exclusive end. Use `personal` when
  available or an explicit IANA zone. The tool also supports calendar weeks,
  months, quarters, years, fiscal quarters and years, and adjacent business
  days. A local day can span 23 or 25 hours.
- `get_calendar({})` returns working weekdays, holidays and calendar rules.
- `convert_units({value:"2.5", from:"kg", to:"g"})` returns a decimal and
  an exact fraction. Only compatible physical units can be converted.

For agent queries, monetary aggregates on declared fields and conventional
`*_cents` fields with a `currency` or `currency_code` column must group by
the code or filter to a single currency. A scalar saved metric checks
for a second currency group and rejects mixed or invalid codes. A scalar
watch requires a single-currency filter on such a field. A reporting target
does not supply a missing source code or perform foreign exchange. With
no known currency, 12345 cents stays in cents. With a verified USD code
and scale 2, the metric displays USD 123.45.

For single-currency installations, the separate `agent.display_currency`
setting can supply a display code for explicitly scaled amounts in charts.
Leave it unset when the source currency is unknown.

## Extend and verify

Add a typed setting to `operatingFields` in `serv/operating_context.go`
and project it in `operatingLayers.resolve`. The console builds its forms
from the registry. Keep large lists behind a read-only function in
`agent/operating.go`. New source measures usually need only a setup edit.
The SaaS demo's currency columns are part of fresh provisioning. Existing
databases need their own verified currency data or setup declarations.

To add a summary field or a named section, extend `organizationFields`
in `serv/organization.go`. The editor, validation and agent projection use
that registry. Each demo ships its own `examples/<demo>/organization.json`
as a revision-zero sample. A saved edit takes precedence, including a
deliberately cleared profile.

The demo test provisions isolated projects, freezes the clock across a
date boundary, saves a personal override and checks both agent paths.
The model-free run covers five demos with Docker. The live run also checks
the organization name and a team nickname from each demo. It checks
amounts, units and executed aggregates against a separate database query.
A separate SaaS check saves a Saturday week start as the demo administrator,
then asks as a member for last week's invoice count and total. It compares
the answer with a database aggregate over fixed dates. Supply the API key
in the environment for the live run.

```sh
GJ_OPERATING_DEMOS=1 go test ./cmd -run '^TestOperating(ContextDemos|ReportingWeek)$' -count=1 -timeout 12m
GJ_OPERATING_LIVE=1 GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna \
  GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY go test ./cmd -run '^TestOperating(ContextDemos|ReportingWeek)$' -v -count=1 -timeout 12m
```
