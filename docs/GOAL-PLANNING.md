# Plan changes to business records

Describe the values you want specific records to have. DeepORG reads those records, uses registered actions to find a route, and shows the steps for the owner to approve. When the values already match, the plan has no steps. When the planner cannot find a permitted route, DeepORG leaves the records as they are.

## Register the actions

In Setup, open **Goal planning** to add actions and state machines for connected databases. Each save checks the active settings revision and records the new definitions in Settings history. You can also edit `goal_planning` using `deeporg config export` and `deeporg config apply`. An embedded Go host can register definitions using `serv.OptionSetGoalPlanning`. Test configured actions against the connected tables with the roles that will use them.

```yaml
goal_planning:
  actions:
    - name: raiseOpenTicketToHigh
      source: app
      table: support_tickets
      description: Raise an open ticket from normal to high severity.
      require: {status: open, severity: normal}
      set: {severity: high}
    - name: raiseOpenTicketToUrgent
      source: app
      table: support_tickets
      description: Raise an open ticket from high to urgent severity.
      require: {status: open, severity: high}
      set: {severity: urgent}
```

Each action updates one existing row by its primary key. `require` matches stored values and `set` lists fixed assignments. Both use non-null scalar values. Use an explicit `schema` when multiple schemas in a source contain that table. An optional nonnegative integer `cost` defaults to one. Lower total cost wins, with step count breaking ties. Names are unique across actions and transitions.

A `state_machines` entry declares `source`, `table`, optional `schema`, `column`, `initial`, and `transitions`. Each transition has a `name`, `from`, `to`, and optional `cost`. Registering a state machine also protects its column on regular GraphJin writes. Check existing insert and update paths before adding one. Apply database constraints for invariants that must hold across other writers.

Use writable SQL base tables with a single-column primary key. Callers need read access to the key and modeled values and permission to update the affected fields. Registered actions also work through Core's named-action interface and honor the same guards and caller permissions. Review any database triggers or side effects when deciding which changes to register. DeepORG keeps goal proposals under owner approval even with autonomy enabled. See the [Core contract](../core/DATA_OPERATIONS.md#plan-from-registered-actions) for supported databases and planning limits.

## Use a plan in DeepORG

| Place | Example |
| --- | --- |
| Chat and Inbox | After Support ranks the tickets, ask for specific escalations. The worker discovers the tickets and actions, then holds the resulting route for the requester. |
| Universal Documents | Create a ticket form with operation `goal`, the ticket ID, and the desired severity. A submission uses the saved form revision and the submitter's permissions. |
| Watches and routines | Ask a routine to propose flagging an active account when a verified SLA breach meets the chosen rule. The routine needs fresh row evidence and a measurable outcome with a follow-up window. |
| Tasks | In a task conversation, ask to reach the desired business state. The task trail records the route's result and the verdict of any immediate saved verification. Task closure uses the normal verification flow, including any configured delay. |
| Multiple sources | Ask to flag an account in CRM and then pause a named order in ERP. The worker passes the explicit ordering to Core. Each source that receives a write needs a durable receipt. |

The public MCP endpoint takes a plain-language instruction through `ask_graphjin_agent`. The internal worker builds the database request and displays the ordered steps in the existing approval flow. Use Core's reviewed mutation for a direct edit, a named action for a prescribed operation, and an atomic change set for writes that must commit together.

To see available options, ask “What changes can this work order go through from its current status?” The worker checks configured outcomes for the specific row through Core. Its answer reflects current values and the caller's permissions. An investigation creates no approval. If the search is limited, the result can omit reachable outcomes.

Time-limited record tasks remain scoped to the exact transition their owner granted. A [recurring Blueprint action policy](../serv/blueprints/README.md#reuse-an-action-policy) can also require several transitions on one record. The planner must return the exact steps in the delegated order. The owner reviews one plan per record in Inbox. An interrupted policy plan can resume the reviewed steps only. A different route requires a new delegation.

## Continue an interrupted plan

Plan steps commit separately. If a plan is interrupted, open the original approval and use **Resume plan** once it is available. DeepORG checks source receipts and resumes from the last confirmed step. After expiration, **Check committed steps** reports prior commits without running additional writes.

If the reviewed route changed, select **Find a replacement plan** on the original approval. The review shows the confirmed commits, removed steps and replacement steps before you decide. Approving that replacement rechecks the receipts and the current records. Core excludes actions already committed for the same record in the original plan or any earlier replacement. Repair requires the original run and intact receipts.

Use explicit dependencies only when earlier committed work may remain in place if a later step fails.
