# Simplifying permissions in DeepORG

**Design proposal for review** · [Implementation plan](permissions-plan.md) · [Current identity and permissions](../IDENTITY.md)

The [permission framework proposal](permission-framework.md) works backward from [50 requests](permission-framework-cases.md) to cover groups, individual time windows, bot requests and controlled disclosure of report sections.

An account admin should be able to invite Casey to work in Support, see exactly what Casey could change, and predict what will stop working when Casey moves to Finance. Casey should be able to answer the same questions about a bot doing work on their behalf. Our usability target is one minute per question, without opening configuration files.

The proposal keeps one standing access profile per membership. Admins define the profile once. People delegate a smaller piece of work when needed. DeepORG explains each decision using the checks that enforce it. The [implementation status](permissions-plan.md#implementation-so-far) distinguishes the working console and service from the broader design. The [timed exercise](../../serv/web/usability/README.md) tests twelve common tasks in a sample account.

[Example](#one-person-through-all-four-phases) · [Administration](#what-people-manage) · [Engine](#how-the-engine-gets-simpler) · [Explanations](#what-an-access-answer-means) · [Delegation](#how-delegation-and-temporary-access-work) · [Reviews](#how-access-stays-current)

## One person through all four phases

Assume Operations has a database with customers and tickets. An installation admin has configured a data role with regional filters, limited columns and update-only writes on tickets. The example assumes the source also permits these writes. The names and numbers below illustrate the proposed interface.

1. **Understand access.** Casey opens **My access** and sees “Tickets · Read tickets in your region and update status.” **Why?** shows that Operations permits changes, their Support profile includes the source, and the role restricts records and fields. A specific ticket outside the visible set returns “Unavailable.” The answer gives away nothing about whether the ticket exists.
2. **Simplify administration.** An admin invites Lee and picks **Support**. Before sending, the admin sees that members can change status but cannot delete tickets. They add Lee to the Escalations team. A separate choice is needed to let Lee review requests. Giving Lee account administration would leave the data profile alone.
3. **Simplify delegation.** Casey asks a bot to follow ticket 42 until Friday. It may read that ticket and ask before changing its status from open to pending. The proposed change names the record, field and transition. A second ticket, a different transition or a new recipient needs its own authority. A stricter source rule still applies.
4. **Maintain access.** Casey moves to Finance. The admin previews the profile switch. Ticket updates end, the follow-up will need reauthorization, and Escalations review rights remain until explicitly removed. The admin removes those rights in the same account draft. Any old approval fails its next check. A private report Casey owns stays private.

The last step is a useful test of the design. A screen that reports only changes to database access would miss the surviving review privilege. A system that automatically removes every team membership would discard intentional cross-team responsibilities.

## What people manage

| Person | Everyday choices | Details available when needed |
| --- | --- | --- |
| Installation admin | Which accounts may use a source, which data roles they may assign, and which features are enabled | Source write modes, table visibility, role rules, identity mapping, system and source capabilities |
| Account admin | Invite a person, assign a profile, add teams, appoint reviewers and publishers, review changes | Profile definitions inside delegated limits, exceptions, account history and affected memberships |
| Member | Inspect my access, request a specific change, choose what a bot may do, share work and withdraw it | Grant owner, exact scope, duration, approval route, recipients and history |
| Reviewer or publisher | Decide an eligible request or publish a definition for a particular team | Current team authority, evidence, affected audience and applicable restrictions |

An installation admin can manage an account without belonging to it. Business data, personal work and private bot activity still require their own authorization. The authority to assign a role can exceed the admin's personal data access. For example, a personnel administrator may assign a payroll profile without reading payroll. The UI must explain which management right permits the assignment.

### One profile per membership

Use **Access profile** as the console name for today's account access label. Retain the account and label ID, API fields, assignment, data role and source limits. Preserve label-specific knowledge, bots, memory settings and publication boundaries. A rename keeps the same ID. Changing profiles must never relabel old conversations or move private memories into another audience.

A profile is a named selection of allowed sources and one delegated data role. The profile page shows their combined effect. The example below is the view of a manager authorized to inspect these policy details.

| Support profile | What members can do | Where to change it |
| --- | --- | --- |
| Customers | Read selected fields for their region | Data role |
| Tickets | Read regional tickets, update status only | Data role and source write policy |
| Billing | No access | Profile, if the account permits it |
| Support handbook | Available to this profile | Capability audience |
| Escalations review | Assigned separately by team | Team membership |

The last two rows explain related settings. Saving a profile writes only its actual fields. A shortcut to another editor shows the authority required and which other accounts or profiles its changes may affect. Keep installation settings and account edits in their own revision and audit boundaries.

- **New accounts** start with no sources. After connecting a source, offer a guided first profile. Pick eligible sources, default to read, choose a delegated role, inspect the result and explicitly assign it. Never grant access automatically to existing members.
- **Invitations** initially show “No data access.” Let the admin explicitly pick the current default by name. Save the selected ID. Existing membership additions that apply a default keep that behavior and show the resolved name. Changing the default leaves current assignments alone. Existing members accepting invitations retain their existing grants.
- **Templates** such as Read only or Operator produce editable drafts from approved choices. If no suitable role exists, explain what the installation admin must supply. Never approximate “update tickets” with unrestricted source writes. A template carries no live inheritance or authority.
- **Advanced rules** remain editable through their existing owners. Show verified identity roles, custom filters, presets, blocked operations and inherited row restrictions accurately. If a rule cannot round-trip through the simple controls, preserve it and link to the advanced editor. Do not silently regenerate it.
- **Teams** organize work and carry independent review and publication rights. Joining a team never adds a profile. Reuse saved selections as explicit bulk assignment drafts where useful. Avoid permanent unions of roles across all teams.

Two profiles with identical data rules can have different audiences and histories. Keep them distinct even if a review suggests consolidating their rule definitions.

### Where people look

Use the same access detail component in **My access**, **Accounts → People**, **Profiles**, the bot's existing **Effective access** view and a resource's **Who has access?** action. Open at the selected account. Start with a short sentence about the action, then reveal conditions, who controls them and an eligible next action. The user can move from a person to a visible resource and back.

A person page separates **Administration**, **Data**, **Teams**, **Bots and delegated work**, and **Sharing**. Show only sections the viewer can inspect. A profile editor works from the same summary, with an editable draft and a difference view. A failed check in chat or a form links to the appropriate explanation or request when the viewer may know the resource. Avoid dead links to settings only a different admin can open.

Before applying a draft, show **Gained**, **Lost**, **Still allowed elsewhere** and **Needs checking**. Distinguish losing the last path to an operation from losing one of several paths. Group by affected people and resources. Include affected profiles, defaults, invitations, bots, schedules, approvals and shares when their dependencies are known and visible. Partial coverage gets an explicit warning. Unknown impact must never appear as zero.

For example, “Removing the Analyst role retires two profiles and clears 17 assignments. Restoring the role later will not restore these assignments.” Show the affected people before confirmation. This consequence already follows from [account policy clamping](../../serv/workspace_policy.go). Retain it.

## How the engine gets simpler

Reduce the number of places that make a policy decision. Keep the different facts each decision requires. The target is one path for resolving a subject, one owner for each kind of rule, and one way to describe a checked operation.

### What we can remove

| Duplication or complexity today | Proposed change | What survives |
| --- | --- | --- |
| [Workspace role selection](../../serv/workspace_policy.go) and [background member lookup](../../serv/workspace_directory.go) interpret related membership facts | Resolve fixed, verified or explicitly delegated service identity through one typed subject resolver. Keep entry-specific credential verification | Immutable membership, numeric source identity, verified claims, account selection and separate management authority |
| The editor, stored source maps and Core carry subtle meanings for missing, false and true | Decode at boundaries into explicit source limits. Use a small intersection operation for account and profile limits | The scoped [store join](../../serv/store_workspace_documents.go), compiler checks and wire format |
| [Setup](../../serv/web/src/pages/AdminSetup.jsx) reproduces [Core's related-table traversal](../../core/source_access_related.go) | Have Core report the filter origins while computing the rule. Use that path for saved policy and staged edits. Remove the JavaScript traversal | Database-side filtering, AND across distinct references, OR across alternative keys to the same target, null handling, depth, cycles and overrides |
| Several screens infer effective rights from configuration | Return a typed result from the owning check, with optional reasons. Render that result across surfaces | Each domain's exact authorization and redaction checks |
| Account editing mixes validating a draft, writing memberships and recording a diff | Extract one deterministic change planner. Preview and commit share its output format and validation | Account lock, atomic change batch, no-op behavior, revision and audit entry |
| Bot restrictions, time limits and approvals can each grow their own lifecycle | Share validity, revision, revocation and allowance checks for bounded grants. Leave existing evidence and effects in their owning stores | Reviewed targets, one-shot decisions, provider identity, receipts, consent and delivery checks |
| Every new feature can invent its own set of switches | Derive supported actions and settings from the existing registries and the enforcing handler | [Source capabilities](../../core/sourcecap), [system capabilities](../../core/featurecap) and [system root policy](../../serv/system_policy.go) retain distinct responsibilities |

Avoid a universal permissions table, a separate policy language and a second service that reinterprets GraphQL. Keep independent domain records when they own a transaction, evidence or a lifetime. A shared helper earns its place when a second caller can delete equivalent logic and pass the same tests.

### A small set of decision rules

**Resolve the authority once per operation.** Distinguish the verified viewer, the person or service authorizing execution, the acting bot or worker, and the destination. For direct work these usually collapse to one membership. A management inspection never becomes a session for the subject being inspected. A service has its configured identity and the owner's allowed sources. It gets no installation management role.

**Intersect limits.** For managed accounts use `None < Read < WriteEligible` per source. The lower of account and profile wins. WriteEligible means Core still has to authorize the operation on every referenced table and field. An absent source is None. Preserve Core's separate unrestricted context for callers that legitimately have no managed scope. Never convert missing managed data or a failed lookup into an unrestricted context. Preserve the distinction between an empty and an unspecified allowed-role list too.

**Keep complete alternatives together.** One eligible authorization must cover the exact operation, target predicate, input values, fields, purpose and conditions together. If one rule allows reads across a region and another allows a status update on ticket 42, they never combine into regional write access. For a multi-root operation, use one coherent authority context and check every root, relationship and effect before writing. A provider performing a separately published task gets a separate evaluation. Never combine provider and requester rights.

**Treat approval and notification as conditions.** A write can require both. A denial wins over an approval. A mandatory human decision cannot be removed by a task setting. Keep incompatible requirements blocked until all can be satisfied. A notification obligation requires a supported durable delivery path. The menu can be short even when the enforcement model has several independent dimensions.

**Check the audience separately.** A valid read or edit says nothing about who may receive its result. Recheck the owner, current recipient, object grant, evidence and revision as the domain requires. A narrowly approved disclosure covers only its exact output and audience. The recipient gains no general read capability. Apply the same discipline to subscriptions, Inbox links, memory recall, derived summaries, agent history and cached results.

**Revalidate at use.** A decision is an observation at a point in time. Rebuild the context at claim, resume, approval, effect and delivery boundaries. Check the relevant account and configuration revisions, object grants, identity, deadline and audience again. Removing a membership retires its ID permanently. Re-enrollment starts with a new grant. Never revive work by matching a user ID or email.

### How to implement a new permission

Start with one question such as “Can this worker change ticket 42 from open to pending?” Pick the existing operation that performs the change. Classify each new condition by what it does.

| Condition | Where it belongs | Example |
| --- | --- | --- |
| Who can authorize the work? | Select one authority at the trusted entry point | Casey delegates a task under the Operations membership. |
| What is always out of bounds? | Apply mandatory limits for that entry point and the resource | The account excludes Billing. The ticket must be in the permitted region. |
| What exact work is covered? | Bind one operation to the current authority and any narrower grant | Ticket 42, status only, open to pending, once before Friday. |
| What must happen before or after? | Attach obligations enforced by the existing executor | Obtain Casey's approval and record the result. |
| Who can see the outcome? | Run the destination's existing access check | Casey can get a private result. A team update needs separate evidence. |

The engine can narrow a query by applying both the original filter and the additional constraint. It need not decide whether two arbitrary expressions are equivalent. For example, bind the ticket ID and expected status as additional guards while Core still applies the regional filter. Check the affected count. If a driver cannot enforce the combination, refuse that operation. Never fetch a broader result to filter it in the client or model.

For maintenance, keep two consequences explicit. Narrowing a mandatory limit can only preserve or remove eligible operations. Removing one grant can leave a different complete path intact. Test both properties when adding an executor. A label switch replaces the standing path and can both add and remove access.

## What an access answer means

A result names the question it answered. The UI must distinguish these levels of evidence.

| Question | Evidence | Honest answer |
| --- | --- | --- |
| Is this source included? | Current account and profile limits | “Reads allowed by the account. Changes depend on table rules.” |
| Could this role update tickets? | Compiler policy for that source, role and operation | “Status only, on matching tickets.” |
| Can this document be planned? | Authorized Core preflight | “The operation passed preflight. Current row values still matter.” |
| Can I edit this visible ticket? | Current caller's keyed row inspection | “Status is editable now.” Revision and write guards still apply at submission. |
| Can the bot perform this action? | Owner, capability, grant, budget and approval checks | “Needs your approval” only when approval is the remaining step |
| May I send this report? | Current report and recipient evidence checks | “Can deliver this revision to Lee.” Recheck at delivery. |

Return a status of `allowed`, `denied`, `conditional` or `unknown` for the stated question, an evidence level, remaining checks, obligations, safe reasons and an opaque freshness marker. Unresolved identity, missing coverage or a provider that has not been contacted are never positive evidence. Hidden resources are omitted from lists and indistinguishable from missing resources on direct lookup. Only the normal execution path may perform an action.

**Why?** should explain the nearest actionable constraint first. Expand to show contributing rules within the viewer's rights. An account admin may see a delegated role name and a constraint summary while the exact filter is visible only in Setup. Members see their usable capabilities. A manager cannot browse someone's private prompts, files, memory, credentials or record values. Do not disclose their existence via counts, search results, error variants or linked IDs.

## How delegation and temporary access work

Use a common form for a person, a bot or a task. Show who authorizes the work, who will perform it, the exact operation and records, whether approval is required, who may receive the result, and when the permission ends. Start with the smallest useful selection. Keep duration, allowed uses, amount and spend separate. Offer only constraints supported by the actual execution path.

| Choice | What the server must enforce |
| --- | --- |
| No access | Exclude the selected operation within this scope. Show any other independent paths that remain. |
| Read only | Permit eligible reads only. |
| Ask first | Hold the exact proposed effect for an eligible reviewer and revalidate before applying it. |
| Change and notify | Permit the bounded change and durably record an obligation to notify the designated recipient. |
| Change | Permit the bounded change and record its outcome. Mandatory approval and notification policies still apply. |

Use the last three choices only for actions with matching implementations. Direct database writes that cannot be intercepted for approval must not be described as “Ask first.” Existing connector approval requirements stay in force. A profile granting direct write access must make that route visible even if a bot has stricter rules.

### Two kinds of temporary access

1. **Delegate within existing authority.** Casey can limit the bot to ticket 42. The bot loses the ability when Casey loses it. A task-specific exception can relax an ordinary bot preference only within all hard limits and an explicit grant. A reusable skill supplies instructions and contributes no authority.
2. **Give a person additional access.** A permitted admin can authorize a time-limited, explicitly defined operation outside the person's profile. Start with a named, read-only report under a separately delegated data role. Execute only that approved definition with the recipient's own source identity, the delegated role, fixed source scope and validated inputs. Keep the normal profile, general catalog, bot audiences, memory and sharing unchanged. If the engine cannot isolate this path, leave the feature disabled. Never install a second standing role or switch the user's whole session.

The second case needs explicit installation delegation of the eligible definition and role, account authority to issue it, and separate review of any self-grant. Restrictions that apply universally must be enforced on both paths. A report that could expose unrelated columns, permit arbitrary query parameters or serve as a general role switch is ineligible. Any relaxation of a profile restriction must appear in the preview. No forwarding, background use or re-delegation by default.

Providing a **service** is a third situation already familiar from [agent collaboration](agent-led-collaboration.md). A finance owner may authorize a specific check and share a permitted decision. The requester receives the checked output. The finance identity stays with the provider. Use the existing work and disclosure paths for this case.

### Ending access

Show the active grants on the relevant person, bot, task and resource. Offer **Revoke** with a preview of work that stops, work that survives through another authority and effects already committed. Expiration uses server time even when the scheduler is down. A renewal creates a fresh reviewed revision. A withdrawn parent invalidates downstream work. Pending decisions cannot restore it.

A completed external effect may be irreversible. A pending external response can require reconciliation. Report these states explicitly. A compensating change needs fresh authorization. Withdrawing a grant never promises to erase information a recipient already received.

## How access stays current

The first review should work without a language model. Show expiring grants, inactive owners, pending work that has lost authority, team responsibilities that outlived a profile change and profiles with matching configured rules. State exactly what was compared and which dependencies remain unknown. Give each finding an owner and a link to the ordinary change preview.

For usage reviews, distinguish “No successful use observed over 90 days of complete coverage” from “Only 12 days recorded.” Seasonality, emergency access and legal obligations are reasons to ask the owner. Never automatically remove a grant just because it is rarely used. Keep exceptions with an explicit reason and next review date.

An admin can ask “Who can change ticket status without approval?” The answer should group direct and delegated routes, show conditional cases separately, identify any unexamined routes and offer the authorized evidence. A member can ask “Why did my bot stop?” The answer should show what changed and how to request a new decision without revealing private information about a reviewer. The lead can explain the result or prepare a draft. All counts, checks and changes come from typed service operations.

## How we judge success

Test an installation admin, account admin, member and reviewer on realistic tasks. Compare completion time, excess access granted, missing access, prediction of downstream effects and ability to withdraw a grant against today's flows. A faster edit that grants the wrong scope fails. Require identical decisions for existing policies, including rare custom rules, before retiring any old path.

The [implementation plan](permissions-plan.md) defines the release gates. The design uses OWASP guidance on least privilege and periodic access review, and on binding approval to the actual effect at execution. [Authorization guidance](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html) · [Transaction authorization guidance](https://cheatsheetseries.owasp.org/cheatsheets/Transaction_Authorization_Cheat_Sheet.html)
