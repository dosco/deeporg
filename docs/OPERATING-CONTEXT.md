# Operating context

A run has one clock and a set of typed settings. DeepORG resolves them on
the server after selecting the account. A memory, conversation, bot
instruction or request attachment cannot change these settings.

For a table or column, use [Catalog definitions](BUSINESS-DEFINITIONS.md)
to publish a meaning, interpretation or verified calculation through
team review. The lead, workers and scheduled runs use the same label
boundary as the organization profile.

New private artifacts, memories, bot notes, review requests and metric
choices are scoped to the label in effect when they are written. Team
reports also require a matching label and database plan. Explicitly
published bots and skills remain available to their approved audiences.

## Guided setup

Open **Operating context → Guided setup → Start setup** with an active
access label. Administrators without a label can prepare a shared account
profile. Selecting a different label for administration has no effect on
the guide.

1. Choose **Preview sources**. Check what the agent will receive. The
   preview uses the current profile, reporting zone, shared events,
   visible table and field names, measures and known terms. You can opt in
   to include visible saved query titles and the titles of documents you
   own. Personal settings, row values, query text and document bodies stay
   out of the worksheet.
2. Add any facts you want to provide to the configured model. For example,
   “We run an online research collective. A circle is a group that reviews
   a study.” Choose **Generate private draft**. The guide suggests a
   description, how people participate, one term and questions to resolve.
   You can revise your notes and generate another draft.
3. Review each suggestion separately. Administrators can fill empty fields
   in the existing profile editor. With an active label this edits only
   that label's profile. Members can edit a term and send it for
   [team review](BUSINESS-DEFINITIONS.md#community-knowledge). Check dates
   in calendar settings and verify source units with the setup administrator.
   Generating a draft never changes settings, memories or shared knowledge.

The console uses `GET /api/v1/accounts/{account_id}/agent/context/guide`.
Add `?titles=1` to opt in. POST to the same URL with the returned `basis`
and optional single-line `notes` of up to 1,200 characters. Each sample
includes at most 12 tables with 10 fields each, 12 measures, 12 events,
8 query titles and 8 document titles. The service checks the active
membership, label generation, access revision, settings and preview before
and after the tool-free model call. On a conflict, preview again. The
configured lead model and normal usage budget apply.

The lead and workers can load the built-in `organization_onboarding` and
`community_knowledge` skills for guidance. Their instructions are shared.
The service supplies each run's authorized facts separately. Scheduled
runs can use published entries and flag open questions for a person.

### Classify private items from an earlier installation

Labelled agents cannot read unclassified private artifacts. In **Operating
context → Unclassified private items**, an owner can assign a writable
memory, saved query, workflow, fragment, annotation, agent profile or skill
to their current label. The inventory shows metadata and withholds memory
and annotation text. Leave uncertain items unassigned. Only assign an item
when you recognize it and have verified its intended audience.

The console uses `GET /api/v1/accounts/{account_id}/agent/context/legacy`
and posts the selected `id`, `revision` and `access_revision` to the same
endpoint. The service determines the label from the signed-in membership.
There is no bulk assignment or agent action. Assignment may change a
name-derived ID. Old conversations, shared items, published content,
bot notes and personal metric choices have separate access rules and
are outside this inventory.

## Configure a deployment

1. In **Setup → Operating context**, an installation admin sets defaults
   and describes numeric fields whose units or currencies are missing
   from the schema.
2. In **Operating context** in the user workspace, account admins can
   override the reporting calendar, display defaults and reporting currency.
3. In **Access label overrides**, choose an existing access label to set
   reporting defaults and profile details for its members. Manage assignments
   in **Account access and teams**. The selector leaves your own access unchanged.
4. Members can set their own time zone, locale and display units for this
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

Describe the organization, its field or community, how it operates and
the people or groups who take part. The API retains the original keys
`industry`, `business_model` and `customers` for compatibility. A directory supplies the account name automatically. An admin
can copy the existing account description into a draft, review it and save
a version for members. Future edits to either description stay separate.

Use named sections for activities and offerings, groups and teams, physical
or virtual locations, terminology and priorities. A faith community can
describe a service, a mutual aid network can explain who coordinates food
deliveries, and a research group can define the observation protocol. An
online collective can list its meeting rooms. No organization type is required.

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

## Access labels

DeepORG resolves reporting settings one field at a time. Installation
defaults apply first, then the account, then the current access label.
Personal display settings apply last to fields that support them. A
scheduled occurrence still uses its configured time zone. A currency
target never changes a source amount or supplies a missing currency code.

The account profile is shared. Put information for a particular audience
in its label profile. Nonempty summary fields replace shared values for that
audience. For a section such as teams, a private entry replaces a shared
entry with the same name, ignoring case. Other shared entries remain visible.
Clearing an override restores inheritance. Organization name and source
measures stay under account and installation control respectively.

A member sees their assigned label's name, description and overrides.
An unassigned member inherits only the shared layers and personal settings.
The lead and workers receive the same permitted profile. The organization
lookup reads only that snapshot and accepts a section key. A label's text
cannot grant data access. Members with the same data role or identical
source permissions can have different profiles.

Scheduled runs resolve the owner's current membership at delivery. A
reassigned member cannot resume a queued turn or read messages, history
or run events recorded under the previous label. Deleting and recreating
a label starts a new scope. Pre-upgrade and unlabelled turns remain
available under the existing ownership rules. Thread titles remain with
the owner. A conversation using a label description or a saved label
layer requires matching labels for sharing, including summaries. A display
name alone leaves the existing owner-approved sharing rules in place.
Feedback and experience exports omit the content of labelled answers.
These controls cannot retract copies already read or exported.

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

Isolated demos can provide an initial list of source measures in
`measures.json` beside `organization.json`. The coffee, packaging and
fabrication demos use this for kilograms, square metres and panels. A
saved installation layer replaces the initial list, even when cleared.

A scale of 2 means 100 stored units per major unit. Use a fixed
`"currency": "CAD"` only when the source guarantees that code for the
whole field. Omit both currency fields for physical quantities. The service
validates names and types against the catalog. Detail lookups apply the
current caller's source permissions. A saved calculation that depends on
a changed binding needs review before reuse.

### Admin edits for a label

Account administrators can select one of the IDs in `labels` with
`GET /api/v1/accounts/{account_id}/agent/context?label_id={id}`. This
preview excludes personal settings. PATCH the same URL using its
`access_revision` and the chosen layer's `revision`. A stale assignment
or layer revision requires a refresh. The `label` scope accepts the same
fields as account settings. The `label_profile` scope uses the organization
schema without the name. Each layer has its own revision.

```json
{
  "scope": "label_profile",
  "access_revision": "replace-with-current-access-revision",
  "revision": 0,
  "values": {},
  "sections": {
    "priorities": [
      {"name": "Spring launch", "description": "Prepare samples for regional buyers."}
    ]
  }
}
```

## Calendar events

Add an event under installation, account, access label or personal settings.
Each layer can contain up to 48 events. Lists combine across visible layers.
Use any category, such as an observance, grant deadline, sampling season
or volunteer shift. Events supply context. They leave schedule triggers,
workdays and holidays unchanged.

```json
{
  "name": "Evening gathering",
  "kind": "Community meeting",
  "date": "2026-03-01",
  "start": "19:00",
  "finish": "20:30",
  "zone": "Africa/Accra",
  "repeat": "weekly",
  "until": "2026-06-30"
}
```

Include the list in the layer's `events` field. Omitting it preserves the
previous list. Send `[]` to clear it. Dates are inclusive. Leave both times
empty for an all-day event. An earlier finish means the next day. Use
`through` for a single range of up to a year. Repeating events support
daily, weekly, monthly and yearly intervals and an optional final date
`until`. Missing calendar dates and nonexistent local clock times are
skipped. Shared events default to the reporting zone and personal events
to the member's zone. An explicit IANA zone takes precedence.

## How the agents use it

The lead and a directly invoked data agent receive the instant, local
dates, weekdays, offsets, reporting calendar and member preferences.
A delegated worker receives the reporting context. The lead should resolve
personal periods before delegating. Queued turns resume with the original
snapshot. Scheduled runs use the scheduled occurrence and schedule zone,
even when delivery is late. Schedule cadence stays as configured.

In a run's source view, **Inspect run context** shows the saved settings,
profile matches, origins, revisions, role, source grants and matched
definition names for the lead and workers. Grants describe source access.
Row and column policies still apply. This view records the initial context,
excluding tool results and calculated values. The owner needs matching
access, and the service rechecks definition visibility. A change in access,
an older run or a disabled audit can leave the details unavailable. The
audit keeps up to 12 entries within a 14 KiB context budget and marks
incomplete coverage.

The summary includes up to six events overlapping today's reporting date.
Personal events stay out of delegated workers' context.

The following read-only functions are available to both agents.

- `resolve_period({period:"yesterday", calendar:"reporting"})` returns UTC
  timestamps and local dates with an exclusive end. Use `personal` when
  available or an explicit IANA zone. The tool also supports calendar weeks,
  months, quarters, years, fiscal quarters and years, and adjacent business
  days. A local day can span 23 or 25 hours.
- `calendar_events({from:"2026-03-01", through:"2026-03-07"})` returns up
  to 40 occurrences overlapping 1–93 reporting dates. Check `truncated`
  and narrow the date range when needed.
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
GJ_OPERATING_DEMOS=1 go test ./cmd -run '^Test(OperatingContextDemos|OperatingReportingWeek|LabelContextDemos)$' -count=1 -timeout 30m
GJ_OPERATING_LIVE=1 GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna \
  GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY go test ./cmd -run '^Test(OperatingContextDemos|OperatingReportingWeek|LabelContextDemos)$' -v -count=1 -timeout 30m
```

The label cases use two signed-in members per demo with identical source
access, distinct reporting targets and private project names. They check
the console API, model requests, action traces, database aggregates and
final answers. The following check runs a scheduled routine, changes its
owner's label and fires it again. Omit the environment variable for the
scripted version. The live version uses Luna and `OPENAI_API_KEY`.

```sh
GJ_OPERATING_LIVE=1 go test ./serv -run '^TestOperatingLabelIsolation$' -count=1 -v
```
