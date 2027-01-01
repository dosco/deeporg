# A permission framework for DeepORG

**Proposed design** · [50 requests and 13 boundary cases](permission-framework-cases.md) · [Delivery plan](permission-framework-plan.md) · [Current enforcement](../IDENTITY.md)

A shift lead asks, “Give tomorrow’s Support team the handover report during their own shifts. Let them ask for 30 minutes of repair notes. Keep contract terms private. Have Dispatch tell me once if ticket 42 is overdue.”

The lead should review **one plan**. Casey and Rae should have independent limits. Dispatch should get exactly one job. A person opening a preview should never receive the restricted notes. Someone taking over a shift should be able to see what to request without learning that contract terms exist.

The proposed framework has **two primitives**. An operation states exactly what would happen. A grant states who may do it and under which limits. Blueprints put operations in order. Agents help people describe the job. The service checks authority at every effect, including disclosure.

This proposal extends the [first four phases](permissions-plan.md). Existing powers and denials are acceptance constraints. Every new kind of authority starts disabled.

[Reduction](#two-primitives-and-one-question) · [Contract](#the-contract) · [Shift example](#a-complete-shift-handover) · [Groups](#groups-are-a-selection-mechanism) · [Sections and sharing](#what-each-viewer-can-learn) · [Bots](#a-bot-can-ask-for-less-than-a-person-can-read) · [Extensions](#how-the-system-grows)

## Work backward from the jobs

Start with the result someone expects, including what must stay unchanged. Write down the smallest real operation that produces it, the authority for that operation and the evidence required before anyone receives the result. Split a job whenever the actor, authorization, destination or commit boundary changes.

The [case register](permission-framework-cases.md) preserves every question. The grouping is a design analysis of synthetic examples.

| What happened when we decomposed the request | Count | What to build |
| --- | ---: | --- |
| An existing agent operation covers the central question | 28 | Bind verified inputs and reuse its handler. |
| Several checks or actions must work together | 7 | Order them, pin the handoffs and recheck each step. |
| The operation is clear and a decisive input is missing | 2 | Ask for just that detail, keeping the other constraints. |
| A different part of DeepORG owns the decision | 7 | Route to the authorized review, account, grant or Blueprint surface. |
| No legitimate current path exists | 6 | Preserve the refusal. Specify any genuinely missing enforcement before adding a feature. |

The [registered intents](../../serv/permissions_agent.go) describe how the agent communicates with the service. Four comparisons show where the distinctions actually matter.

- **21 and 22** both sound like sharing a report. Delegating a record check requires both people to retain read access. A published fixed report can provide a narrow additional read through an approved role. Treating these as the same read would break a useful feature or widen the first case.
- **22, 23, 24 and 25** involve the same report. The differences are who may issue it, which limit is unresolved, who decides and whether this is a new grant or a use of an existing one.
- **12 and 46** each contain two changes. A transfer and team-right removal must commit together. A ticket escalation can commit the first step and need recovery before the second. The workflow shape cannot decide transaction semantics.
- **20 and 39** are legitimate human operations. A correct interpretation of the words still gives the agent no right to perform them.
- **50** is a permanent negative example. Making it work would weaken the system.

## Two primitives and one question

Use **operation** and **grant** as the two concepts shared across domains. Ask **“Does one current authority path cover this exact operation, with every required check satisfied?”**

| Primitive | Independent meaning | Example |
| --- | --- | --- |
| **Operation** | A precise effect requested from an existing handler. Includes the actor, target, inputs and intended destination. | Release only the approved repair notes from saved report 83 to Casey in this private view. |
| **Grant** | An accountable authorization covering a set of operations within enforceable limits. It may be derived from current policy or explicitly issued. | Morgan allowed Casey to see those notes during this shift from 11:00 until 11:30, subject to current membership and report rights. |

The two are independently variable. The *same operation* can be permitted at 11:15 and refused at 11:30. The *same grant* can cover a private view and refuse forwarding it. Store only an operation and the system loses independent withdrawal, history and budgets. Store only a grant and it cannot tell what will actually run. A single combined record would have to carry both versions and both identities to make the distinctions again.

Two is the proposed minimum for these cases. The count separates reusable authorization concepts from domain operations, trusted facts, workflow states and durable records. It makes no mathematical claim about all possible policy languages. Putting arbitrary code in a condition would make the count meaningless.

### Reduce the 50 requests to their deciding checks

Each ID appears once below, grouped by the question that determines the outcome. The [case register](permission-framework-cases.md) gives the precise inputs and the change that must fail. These are examples of applying the two concepts. They require no new workflow enum.

| Cases | Operation the service must bound | Where a complete grant could come from |
| --- | --- | --- |
| 01, 02, 03, 04, 05, 06, 07, 08, 09, 10, 32, 35, 36 | Return a scoped fact, reason or comparison at the requested evidence level. | Caller-visible data or authorized management inspection. Check each subject and withhold unsupported conclusions. |
| 11, 20, 43 | Create a link for one account, address, role, team and profile. | An issuer authorized for that precise invitation role. Admission still checks the intended recipient. |
| 12, 13, 14, 15, 16, 17, 18, 44 | Apply the smallest selected membership or policy diff. Check the outcome separately. | Current management authority for every component and the exact reviewed impact. A peer comparison supplies no authority to move someone. |
| 21, 26, 27, 30, 41 | Delegate an existing read or one guarded proposal for a bound record. | Eligible owner, eligible executor and task limits together. A business change adds a separate owner decision. A missing key leaves no bound operation. |
| 22, 23, 24, 25, 42 | Issue or use a bounded view of one published report. | The admin’s delegated issuance right covers creation. The resulting recipient grant covers use. Neither permits an unrelated query. |
| 31, 37 | End or extend one existing grant at its current revision. | A current right to manage that specific grant. Its holder may lack this power. |
| 33, 38, 45 | Record a follow-up or response for one recipient. | Review authority for the question, recipient authority for the reply. Neither includes renewal. |
| 34, 39 | Show or decide a pending request. | The right to see the review and the right to decide it are tested independently. |
| 46, 47, 48 | Perform the next transition, release a verdict or dispatch one reviewed message. | Separate local permissions per operation and actor. A Blueprint sequences the steps. |
| 19, 28, 29, 40, 49, 50 | Resolve a requested effect the current system cannot safely supply. | Stop. No enforceable timed replacement, onward delegation, general timed write, campaign, external audience or combined grant. |

### Why keep both concepts?

Take two grants. One covers changing the status of ticket 42. The other covers changing the priority of ticket 43. Storing a list of allowed tickets and a separate list of allowed fields produces four combinations. Two were never approved. Preserve the relationship **within** each grant. Match the requested operation against each complete grant in turn.

The [executable counterexamples](testdata/permission_framework_test.go) also hold the grant constant while changing one of the membership, executor, action, capture, field or destination. In the opposite direction they hold the operation constant and change authority, allowance or time. A design that loses one of these distinctions cannot preserve the expected answers.

### What became of the other concepts?

| Candidate | Where it belongs | What would break if dropped |
| --- | --- | --- |
| Person, team, bot, service | Authenticated identities and relationships. A group selects eligible bindings. A bot identifies an executor and an accountable owner. | A replacement membership could inherit access, or a different bot could spend a grant. |
| Resource, capability and scope | A registered operation with a typed target and constrained arguments. | Checking status could become changing status, or ticket 42 could become 43. |
| Conditions and limits | Typed restrictions on one grant, checked against current facts and claim history. | A correct recipient could read after expiry or consume a third use. |
| Approval and notification | Obligations attached by trusted policy or the grant. Evidence of satisfaction belongs to the owning review or delivery service. | A caller could bypass a mandatory human decision or silently drop notice. |
| Audience and channel | The destination of an output operation. A change of audience requires its own authorization. | A private read would imply disclosure to a channel, model or export. |
| Request, approval, renewal and revocation | Protected operations against existing workflow or grant records. They have their own authorized actors. | A requester could grant itself access or renew after withdrawal. |
| Decision, evidence, usage and receipt | Outputs of verification and execution. None is a transferable credential. | The service could confuse a preview, a spent use, a committed change and a delivered result. |
| Job, schedule, Blueprint | Orchestration over operations. A release describes requirements. An assignment binds local actors and grant references. | Importing a job could import the publisher’s privileges. |

There is no new policy language or general-purpose allow table. Keep the compiler, memberships, approvals, report grants and connector controls as the sources of truth. A derived grant is a short-lived view of one coherent existing path. Never materialize broad per-row grants for ordinary queries.

## The contract

### Operation

An operation is a request to an explicitly registered owner, with a versioned input and output type. Use its canonical representation for review and equality. The service binds the following fields from verified context and validated inputs.

| Field | Required meaning |
| --- | --- |
| Context | Installation, account, namespace, immutable initiating membership, responsible owner, actual executing identity and origin. Include bot, job, watch or service binding when relevant. |
| Kind and version | Stable operation identifier, owner and exact contract version. Distinguish inspect, prepare, execute and release whenever their effects differ. |
| Target and parameters | Typed resource, revision or capture, key, fields, filter or fixed operation reference, old and new values where appropriate. Required limits must be explicit. |
| Result | Exact representation or permitted computation, audience, channel and permitted persistence. No implicit distribution. A no-output action declares that explicitly. |
| Purpose and freshness | Purpose where required, idempotency key for consequential commands and references to the policy, input, target and preview versions needed for revalidation. |

For example, the caller may ask for ticket 42. The server resolves the physical table and the caller’s role. A report open accepts a grant reference and a request ID. The service reconstructs the target from the grant. A model cannot supply a new role, owner, destination, SQL expression, executable predicate or trusted approval.

The framework should accept different domain operations without flattening them into a fixed list of verbs. A row transition needs a current value and affected-row condition. A document release needs a capture and dependency evidence. They share the decision protocol, while their typed validators stay with the handlers.

### Grant

| Field | Required meaning |
| --- | --- |
| Basis | One named authorization path, its issuer or policy owner, scope of issuance, stable ID and authority version. Resolve standing policy on demand. |
| Holder and execution binding | Exactly who can use it in this account, in which execution mode, under whose responsibility. A task grant can be restricted to one specific run origin. |
| Covered operation | An operation contract and exact arguments or a safe narrowing supported by its owner. Bind destinations as tightly as the data. |
| Bounds | Server time in the half-open interval `[start, end)`, allowance and accounting unit, required membership or assignment, workflow state and disallowed substitutions. |
| Obligations | Required reviewer and separation of duties, confirmations, notification or audit requirements. The caller can add constraints, never relax mandatory ones. |
| Dependencies | Exact policy inputs, parents, document or report definition, relevant membership and role choices, schedule, bot, publication and audience revisions. A retired dependency stays retired. |

An explicit grant has mutable lifecycle state, an immutable description of its approved scope and a separately versioned allowance. Renewals rotate authority while preserving use counts. A scope expansion requires a new review. A parent reference is a dependency, never an implicit right to issue children. Explicit grants cannot override hard exclusions.

### What counts as narrower

The simplest safe comparison is exact equality. Add a narrowing rule only when the operation owner can prove it. For a fixed read the owner may allow fewer fields on the same record if the projection remains valid. For a sealed report or reviewed transition require the exact approved definition and inputs. Never compare free-form query text to infer a subset.

| Dimension | Safe composition |
| --- | --- |
| Account, actor, resource and version | Require the same binding or an explicitly supported selection from a verified set. A new identity or capture starts a different operation. |
| Rows and fields | Apply all required predicates inside Core. Intersect allowed fields. A requested field that would be lost requires a revised proposal. An empty intersection yields no result. |
| Time | Take the latest required start and earliest end. Reject empty windows. Show any shortening before confirmation. |
| Uses | Respect every applicable remaining allowance. Decrement the correct counters once per chargeable attempt. A shared budget cannot be implemented by copying its count to each recipient. |
| Output | Match exact representation, recipient and channel. A preview is a separate approved output. Never infer that a summary, export or smaller byte string is safer. |
| Obligations | Require all compatible checks. An approval cannot discharge an unrelated notice or override a denial. Refuse incompatible requirements. |

Issuing a grant is itself a protected operation. The root of this check is existing installation, account or resource-owner policy. The issuer needs explicit authority to issue that kind of grant within those limits. Having read access alone cannot confer that right. A fixed report definition, for example, permits a delegated admin to issue only that publication even if the admin cannot run general queries on the source. This terminates the authorization chain without letting grants bootstrap themselves.

### Evaluation

For an exact operation, start with the intersection of mandatory limits. Consider the paths permitted for this caller and job. A complete path must cover **all** arguments and satisfy **all** obligations. One such path suffices. For a plan with several effects every effect needs a complete path. This places the choice between paths outside the checks for a single effect.

1. **Authorize the question.** Check the caller’s right to discover or inspect the target before returning candidates, explanations or identifiers. Invisible resources receive the same safe response as unavailable resources. An admin inspecting another member does not impersonate them.
2. **Bind the request.** Resolve all names uniquely within the verified account. Validate a closed input schema. Reject unknown, duplicate, incompatible and silently omitted constraints. Resolve relative times once in the preview. Clarify missing facts before producing a confirmable proposal.
3. **Apply mandatory checks.** Use the existing domain handler, account ceiling, applicable source policy, Core role, row and field checks, system capability, provider and recipient controls. A hard denial ends that route. Unknown facts cannot authorize it.
4. **Find one complete path per operation.** All of its guards must hold together. Roles and filters have the semantics of their existing policy engine. Never merge matching fragments of separate grants. If a grant or job was explicitly selected, a different standing right cannot rescue a revoked, exhausted or mismatched grant.
5. **Return the narrowest supported answer.** If several complete paths would spend different allowances, disclose to different audiences or use different identities, require an explicit choice. Present an already available path before asking for extra rights. A harmless equivalent choice can be deterministic. Never consume several grants speculatively.
6. **Revalidate at the effect.** Only the owner can commit, claim, send or release. Repeat the relevant checks at submission, decision, use, resume and delivery. Record exactly what happened. The preview is never an execution credential.

An authority path can require several independent checks. For example, a record delegation requires the owner’s and recipient’s **complete** read checks on the same selection. Conjunction narrows authority. It cannot synthesize a new permission by taking the row from one path and the field from another.

For a protected calculation followed by disclosure, check each operation. A Finance service can compute a payment verdict under its own rights. Shipping can receive the approved verdict under a separate release rule. Shipping cannot use that rule to run Finance’s query. A single grant may cover several steps only when its contract explicitly authorizes each step and defines how many uses the whole attempt consumes.

The enforcement boundary is DeepORG and the effects it controls. Agent instructions, prompt filters and a successful model response have no authority. A tool that can reach an external system outside the checked path must be excluded from a restricted job. The service cannot enforce restrictions on independent database credentials, unmediated provider access or a copy already received by a human.

### What the caller sees

Use the same decision vocabulary across the console, agents and Blueprints. Keep the planner’s state separate from the authorization answer.

| Dimension | Values and meaning |
| --- | --- |
| Binding | Ready, needs a specific input, unsupported, or unavailable. A missing limit is a question. It is never an unlimited grant. |
| Decision | Allowed at the stated evidence level, conditional on named obligations, denied, or unknown. Only a current, complete authorization permits the corresponding effect. |
| Evidence | Policy eligibility, compiler preflight, verified record, current delivery eligibility or committed receipt. Usage evidence has its own time range and coverage. |
| Review | Actor, recipient, reason, proposed changes, unchanged rights, affected people and work, deadline, remaining uses, approver and safe alternatives. |
| Freshness | Opaque review reference bound to the exact proposal and dependencies. A changed effect requires a fresh review. |

Never render “You can read it” from preflight alone. Never turn a successful proposal into “Access granted.” Omit out-of-scope counts and reasons. When authorized, explain the smallest missing piece in the person’s own terms.

## Preserve the existing ways to act

| Authority path | What must still be true | Owner |
| --- | --- | --- |
| Direct work | Current caller, scope, role, source, row and field checks on the actual operation, including discovery and cache hits. | [Core](../../core/request_source_access.go) and [account policy](../../serv/workspace_policy.go) |
| Administration | Installation and account authority remain distinct. Reviewed membership and team changes preserve unrelated rights. | [Account preview](../../serv/workspace_access_preview.go), [invitations](../../serv/workspace_invites_http.go) |
| Delegated task | Both readers remain eligible. A guarded transition requires the issuing owner’s current write permission and separate approval. | [Grant use](../../serv/workspace_permission_use.go), [transition approval](../../serv/workspace_permission_approval.go) |
| Temporary additional access | A permitted admin issues an installation-approved, fixed, account-filtered report under a compatible role. Only the approved projection can run. | [Bounded grants](../../serv/workspace_permissions.go) |
| Service or bot work | Verify the actual execution identity, owner, allowed capabilities, job, budget, trigger and destination. Keep human and service authority separate. | [Bot access](../../serv/lead_extension_access.go), [watch runner](../../serv/watch_runner.go) |
| Disclosure | Recheck the sender, audience, content and underlying dependencies, or the narrow existing exception where the domain supports one. | [Documents](../../serv/document_share.go), [threads](../../serv/thread_disclosure.go), [shared read evidence](../../core/shared_read.go) |
| External effects | Check provider permission, configured tool, exact reviewed arguments, approval, receipt and recovery state. | [Blueprint delivery](../../serv/blueprint_revenue_delivery.go), [approval targets](../../serv/approval_targets.go) |

Controls such as `read`, `write eligible`, `ask first` and `notify` should appear only alongside the operation that can enforce them. A mandatory approval cannot be satisfied by a notification. A required notice needs a durable delivery obligation. If the owner only supports best-effort Inbox updates, label that honestly and withhold any promise of guaranteed notice.

## A complete shift handover

The following example is proposed behavior. Use a frozen capture, two eligible Support memberships, one named bot and an owner who can authorize the specified releases. Assume the participants are already eligible for the relevant underlying data. A section grant alone cannot bypass source policy.

### What the owner reviews

> **Support handover · Tomorrow · America/Denver**
>
> Casey can see the summary from 08:00 to 12:00. Rae can see it from 11:00 to 16:00. Both can request the repair notes for up to 30 minutes during their shift. You decide each request. Contract terms stay private.
>
> Dispatch is asking to check once whether ticket 42 is overdue. Only you will receive the answer. No other ticket details will be returned.
>
> Anyone joining later needs a new review. No profiles, export rights or forwarding rights will change.

Show an explicit roster, common terms and exceptions. Group equivalent rows for readability. Never hide an outlier behind a count. Offer **Change details**, **Review two recipients** and **Review Dispatch separately**. One review can cover identical authority and commit boundaries. It cannot replace another person’s decision. Keep the current invitation, private view, Inbox and approval confirmations.

### Groups are a selection mechanism

Default to a reviewed roster. Resolve a team to a complete set of immutable membership IDs under the selected account. Preserve the originating team as a continued eligibility requirement. A hand-picked list can instead depend on account membership alone. Show this difference in the review.

1. Resolve an exact date, IANA time zone and per-person start and end. Reject missing, invalid or ambiguous local times and overlapping conflicting assignments. Convert to UTC instants, display the local offsets, and bind the schedule version if shifts came from a schedule. Never infer a common end from the latest shift.
2. Apply common limits then per-person restrictions. A per-person exception can narrow an approved ceiling. A wider exception needs its own clearly reviewed authority. Deduplicate identical entries. Do not combine counts or time windows to resolve conflicting duplicates.
3. Preview one batch with an exact ordered set of children. Each has its own recipient, minimum dependencies, time, allowance and audit identity. Revalidate the roster and effects before issue. If a member is missing or ineligible, return a revised plan for human review. A single-account batch commits all or none.
4. After issue, only the child depending on a lost membership, shift or role ends. A renamed team does not end a grant. Leaving and returning never revives it. A newly added teammate gets no child. Revoking the whole batch stops the remaining children. Previously committed work stays in history.

If someone asks for “ten uses for the team”, clarify **ten each** versus **ten shared**. Start with independent counters. Shared use needs a single atomic parent budget and child charge with a common idempotency key. Refuse shared limits until that exists. A standing policy covering future joiners similarly requires separate authority to issue future children. Do not implement it as a flag on a reviewed roster.

### What each viewer can learn

Use separate protected operations for the exact representations of a section. **Hidden** is absence of permission to discover it. **Discoverable** permits only a reviewed label and perhaps a request affordance. **Preview** permits a separately approved representation. **Full** permits precisely the selected content. **Temporary** is a time bound on any of these. Sharing, exporting and editing each need their own operation.

| At 11:15 | Summary | Repair notes | Contract terms | Other powers |
| --- | --- | --- | --- | --- |
| Morgan, owner | Full | Full | Full | May propose authorized releases |
| Casey, approved 11:00–11:30 | Full | Full until 11:30 | Hidden | No export or forwarding through DeepORG |
| Rae, request pending | Full | Approved preview | Hidden | Can withdraw the request |
| Eli, joined after approval | Hidden | Hidden | Hidden | No inherited access |
| Dispatch | Hidden | Hidden | Hidden | One fixed overdue check if separately authorized |

A preview is reviewed material such as “Repair instructions available to the assigned shift.” It can also be a fixed projection computed within the protected service. Never send private text to a model to decide which sentences to hide. A title, existence, count, ordering gap, attachment, total or formula can itself disclose information.

Bind a request for notes to this membership, section, capture, representation, audience and precise interval. At 11:50 Casey can request at most the remaining ten minutes. Show that limit for confirmation instead of silently changing a 30-minute request. On expiry return to the highest independently authorized representation. On loss of the parent right, remove every dependent representation.

Today [document sharing](../DOCUMENTS.md#sharing-and-collaboration) protects the whole document or saved report. The initial section feature should create **separate immutable, read-only releases** from a reviewed capture. Keep the complete report behind its existing checks. Avoid granting the whole document and filtering it in the browser.

- Bind each release to stable block IDs, content revisions, its exact approved output and the inputs that contributed to it. Start with self-contained blocks for which the service can prove complete source, attachment and derivation evidence. Include direct and transitive dependencies. Preserve the existing cumulative history for the whole document.
- A viewer must pass all checks for that release, including its owner and recipient checks. If independent lineage cannot be proven, use the full cumulative evidence or withhold the release. Do not infer that historical dependencies disappeared just because a block moved. A deliberate exception across a data boundary needs its own trusted publication mechanism, such as the existing constrained report definition where applicable.
- Treat human-authored public copy as an independent reviewed publication. The system cannot infer what a person typed from memory. Model summaries, formulas, charts, comparisons and copied fragments retain input restrictions unless an authorized publisher explicitly approves a supported independent release. Never infer permission from a shorter output.
- Construct a fresh permitted response server-side, including metadata and asset references. Apply the same projection to listings, search, page cursors, downloads, comparison, presence, caches, subscriptions, notifications, quoted text, model inputs, retrieval and memory. Unsupported surfaces receive no restricted representation. A filtered release initially has no live editing, history, comments, agent attachment or query definitions.
- Verify sharing separately from reading. Bind sender, exact representation and revision, purpose if required, named recipient and channel. Check the recipient when sending and opening. A link is a locator. A recipient cannot extend the grant, make an onward copy through DeepORG or export without the relevant authority. A new revision needs review. Expiry cannot recall screenshots, delivered emails or bytes a person already copied.

### A bot can ask for less than a person can read

A bot can propose “Check whether ticket 42 is overdue once for this handover.” The host binds the actual bot and revision, owner, initiating user or approved service, job, account, fixed calculation, permitted result, expiry, use count and destination. The model can explain the need. It cannot set its identity, select the reviewer, add recipients or produce an approval.

1. Check whether this exact job is already possible under the bound identity. If so, use the normal authorized path. If unsupported, refuse. If requestable, show only the missing operation. The requester can see “approval required” without learning private record details.
2. Initially require a person to submit the bot’s draft. For unattended requests, require a separate opt-in right to file this type of request for a specific job. The host verifies that right, resolves the current human reviewer, deduplicates by canonical job and scope, enforces rate and denial limits, and sends a minimal Inbox notice. No model tool accepts an approval decision. Text encountered inside a document is never evidence of user intent.
3. Approval binds a job-specific grant. Existing bot visibility, tool policy, service identity restrictions, budgets, owner eligibility, provider policy and limits still apply. Give the job only its registered operations across **every** tool, including helpers, subtasks and retries. If the execution environment cannot prevent fallback to broader caller tools, run an isolated fixed handler or refuse the job.
4. Compute a fixed predicate inside Core or a trusted handler. For a private alert addressed to Morgan, the bot needs at most a delivery receipt. Only release a boolean to the model if that destination was independently approved. No IDs beyond the bound target, row contents, arbitrary thresholds, reusable query, unrelated memory or conversation access. Repeated variations of a predicate can reveal data. Fix the question and budget together.
5. Recheck authority before release. A grant to check cannot also send email, write to memory or issue another grant. A lost owner, changed bot binding or superseded job invalidates only dependent operations. Audit the actual executor and accountable human.

## Requests, review and use

| Event | Durable effect | Failure behavior |
| --- | --- | --- |
| Inspect or preview | No change, no allowance spent, no recipient notified. Keep diagnostic evidence separate from usage. | Ask, withhold or explain an authorized reason. |
| Submit | Record the exact reviewed request, its requester, eligible reviewer, dependency versions and deadline. | Reject changed scope or an unauthorized submitter. An idempotent retry finds the same request. |
| Decide | The current authorized human compares the exact effects. Approval may issue a grant or permit one exact effect. Rejection issues nothing. | Reject replays with different inputs, changed authority and expired reviews. A pending item grants nothing. |
| Use | Resolve the original path, verify the current scope and reserve any allowance at the owning atomic boundary. | No double spend. A failed or uncertain delivery after a committed claim leaves the use spent. |
| Commit and release | Record committed effects and actual delivery separately. Recheck each destination at use. | Resume only from verified receipts. Never resubmit an uncertain external effect automatically. |
| Renew, expire, withdraw | Replace authority on approved renewal. Enforce deadlines on every use. Withdraw dependent rights and pending reviews. | No revival by undo, identity reuse, replay, process restart or a stale cache. |

Distinguish an approval **to grant access**, an approval **to use a protected business operation** and a permission **to release its result**. Granting a task that can propose a write does not approve the write. A mandatory obligation must be enforceable by the handler. A generic approval cannot override system rules, a missing grant or an unavailable provider.

Current standing usage is positive evidence with explicit coverage. Keep successful read, committed change, spent claim, delivered result, pending approval and attempted notification distinct. Preserve the [current capture rules](../IDENTITY.md#usage-and-review-evidence), including cache hits, held changes and scheduled work. A review should offer an explanation, ask the recipient, defer, retain or propose revocation. An empty history never removes authority.

## How the system grows

| New request | Implement it by |
| --- | --- |
| “Let the night shift do the same handover.” | Bind different recipients, intervals and local report references. No new operation. |
| “Repeat the process for every warehouse.” | Use a Blueprint to compose the existing checks, local choices and approvals. Do not put grants, person IDs or credentials in a portable release. |
| “Check once whether this claim needs escalation.” | Register a typed calculation if no existing operation can produce that exact safe result. Reuse the same grant and release protocol. |
| “Send the result to an external person.” | Require a supported delivery owner with verified recipient, policy, review, receipt and retry semantics. Refuse while absent. |
| “The recipient may grant this to someone else.” | Require a new policy for who may issue a narrower child and how it is withdrawn. Refuse by default. |

**The extension test** is whether job 51 can be added as an example plus a binding or a Blueprint. Add a new handler only for an effect the existing owners cannot perform or enforce. Add a framework primitive only with a pair of requests that must differ yet cannot be distinguished by a typed operation, a grant and the existing verification protocol.

The [Blueprint framework](reusable-task-definitions-next.md) should ask what an assignment needs, resolve the adopter’s local bindings and show how to close any gaps. The [team library](../../serv/blueprint_team.go) already distinguishes publication from local adoption. Keep the portable count format closed until a new version explicitly supports typed requirements. A signature, skill, publisher or installation never supplies the recipient’s authority.

The [Permissions Agent](../../agent/lead_permissions.go) is another client. Use optional AxGen decisions to rank supported operations. Feed the same typed planner from ordinary language and explicit controls. Full model reasoning remains available for ambiguous or compound jobs. Neither route can authorize an effect. The [plan](permission-framework-plan.md) sets the gates for shipping each faster path.
