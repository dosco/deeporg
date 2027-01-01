# Onboarding and People & access acceptance scenarios

[Implementation plan](onboarding-and-access.md) · [Permission framework cases](permission-framework-cases.md) · [Usability harness](../../serv/web/usability/README.md)

These are proposed tests and release criteria. An ID identifies an outcome across the HTTP, console, browser and trial suites. A checked-in case description is not a test result. Record the revision, fixture, entry point, identity, expected and observed effect, timing and evidence for each run.

## Fixtures and proof

- **Empty installation.** Start a disposable store and fresh browser profile. Use the printed setup link and the actual sample company. Ada creates Northwind. No preset grants, elevated query session, model credentials or calls to `grantFixtureData`. Keep [the existing sample test](../../cmd/sample_data_test.go) as connection coverage. Its test database uses orders. Build a separate full-sample test for invoices.
- **Established installation.** Prepare Northwind with Sample reader, Billing reader and Finance access profiles, plus a Finance team. Priya belongs to Finance and publishes, without reviewer rights. Casey can review and publish for Escalations. Give a second account, Operations, its own Finance and profiles with overlapping names and IDs. Ada can manage it without joining. Sam can later be admin there with no sources. Include a separate account-only admin and an unprivileged member.
- **Invitation variants.** Use distinct synthetic addresses at `example.test` in independent browser contexts. Lee starts with a login only. Sam is invited into Finance with Sample reader. Jo is invited with no profile while a default exists. Reset between variants, including the one where Lee is added directly. Keep token links inside the disposable installation.
- **Scale and failure.** Include at least 101 members, 26 history events, an event with 26 changes, IDs above JavaScript's safe integer range, non-Latin names, two tabs, changed settings, a delayed response and a controllable outage. Use a test clock for expiry when possible. Isolate every fault from other cases.

**Prove outcomes from both sides.** Before and after a change, compare the reviewed effect with the saved account policy, current invitation state, audit and fresh recipient session. Check `GET /api/v1/accounts/{id}/access/me` and the real permitted or denied operation. Check a bystander and Operations for unchanged access. Where a preview is canceled or blocked, verify that no target row, login, membership, token, notification or other effect was created inadvertently.

For the full sample, send this through `POST /api/v1/accounts/{id}/graphql` as the member. Require a denied read before authorization, one visible result without errors after and denial again after removal. Use an independently known visible invoice ID with `POST .../access/explain` and action `update` to verify that read-only access gives no update permission. Never put business values in the setup check response.

```graphql
query FirstRead {
  invoices(limit: 1) { id }
}
```

## O · New installation and first useful work

| ID | Exercise | Required evidence |
| --- | --- | --- |
| O01 | Use a fresh setup link. Submit an invalid name, then Northwind. Race two submits. Repeat with the name omitted by an old client. | Invalid input leaves the token usable. One first admin and one matching founding membership exist. The old client gets Default account. No implicit data grant. The spent token is gone from the address. |
| O02 | Sign in as Ada with scoped data role `user`. Skip the model, refresh and reopen in another tab. Repeat as an account-only admin. | Ada sees Choose a model and can reach installation setup. The account admin gets accurate help and no installation action. Both can do authorized manual administration. No forced loop. |
| O03 | Connect sample, wait through restart and try FirstRead. Review Give me read access, cancel, defer, skip the model and reopen setup. Review and confirm once. | Connection and table discovery alone leave FirstRead denied, including after deferral. The single audited patch adds the proposed delegation, read-only profile and Ada assignment. FirstRead succeeds. Default, teams and write eligibility stay empty. |
| O04 | Connect a real database with two eligible roles and restricted rows. Repeat with no eligible role, a missing verified identity role and a read-only source. | Explain actual delegation and limits. Ask for any ambiguous choice. No hidden role fallback, inferred account filter, automatic first-profile replacement or invented write permission. A supported manual path or specific prerequisite is shown. |
| O05 | Between preview and confirm add a member, issue an invitation without changing the policy version, change a source or change the role. Repeat on an established account. | No stale first-grant shortcut commits. Show the current effect in the full editor. No previous limit, assignment or pending invitation is silently overwritten. |
| O06 | Check a visible row, no visible rows, a hidden column, no eligible table, a non-database source, a timeout and access removal mid-check. | One bounded fresh authorized query at most after discovery. Report the precise supported outcome. Return no row values, hidden names or stale success. No write, model call or usage attribution for real work. |
| O07 | Interrupt after login creation and after first account creation. Lose a connection-save response. Fail model validation, restart and resume. | Sign in and reconcile first. Create the missing account only once if necessary. Confirm the connection from the new runtime. Previously saved access remains. Only the unfinished step needs retry. |
| O08 | Skip data and model. Open Finish setup later. Follow an invite, password reset, authorization consent, Inbox and a saved work URL while incomplete. Repeat after creating a second account. | Intended destinations survive. An invited member never sees the operator wizard. The new account starts with no source delegation. Existing work remains usable and team creation and invites remain optional. |

## I · One invitation and a confident arrival

| ID | Exercise | Required evidence |
| --- | --- | --- |
| I01 | Use Invite a teammate from Setup, onboarding, People, Finance, a profile and the agent. Separately issue a legacy login-only link for Lee. | Every ordinary path names the account and uses the common review. Only saved selections are prefilled. Lee gets a login, zero memberships, a copyable ID and a way to request admission. No work call fires in the empty state. |
| I02 | Invite Sam as Member, Sample reader, Finance. Create the login via the private link. Try opening the same link again. Remove the profile, then restore it. | Review alone creates nothing. One acceptance creates the membership and ordinary team rights. Sam lands in Northwind, can read invoices and cannot update, review or publish. A second use adds nothing. Removing the profile blocks FirstRead while Finance membership remains. Restoration enables the read again. |
| I03 | Accept as an existing login with another active account. Try the wrong person, then the right person. Repeat with a verified external login and an unverified address. | Only the intended verified identity joins. No duplicate login. Pre-acceptance details stay narrow. The right account opens. Losing membership during redirect prevents stale welcome content. |
| I04 | Set Sample reader as default. Compare Jo choosing no data, an explicit default, a named alternate, and direct additions of Lee by ID with the label omitted and explicitly empty. Repeat without a default. | Jo gets no profile. The default pins its concrete ID. The named choice stays named. Direct omission uses the current default, empty means none. A missing requested default needs clarification. Confirm each actual read as that recipient. |
| I05 | Preview against a pending link. Edit the recipient, team, role, profile or comment. Race a second issuer before confirmation, including when the first preview saw no link. | Every changed review needs confirmation again. Only an intentional replacement invalidates the old link. An unrelated account's link survives. No extra link appears on double-click or network retry. |
| I06 | Lose the issuance response and reload. Replace the link deliberately. Revoke the new one. Test expiry at the seven-day boundary and a loopback address. | Show existing pending state and a one-time copy on successful issue. No secret retrieval. Warn about local sharing. Spent, replaced, revoked and expired links cannot enroll anyone. Distinguish proven history from unknown older outcomes. |
| I07 | Change only the default after issue. Separately change the pinned profile's powers, archive Finance, remove issuer authority or remove and re-enroll the target. | A still-eligible concrete profile remains pinned. Ineligible links fail without partially creating accounts or grants. An existing member cannot be reset through an invitation. |
| I08 | Manually select Account admin. Compare the default path, a manual admin invite, a login-only link, password reset and an already-issued account invitation created before upgrade. | Admin requires explicit choice and affects only the named account. No source is implied. Old links retain their original scope. Login admin and account admin actions have distinct confirmation text and effects. |
| I09 | Interrupt acceptance between identity, membership, team and audit changes. Race two acceptances, replacement and revocation. Reload after a lost success response. | One valid result under serialization. Rollback leaves no partial new grant. Reconcile the signed-in directory before displaying failure or retrying. No duplicate enrollment, audit of an uncommitted effect or leaked link in history, logs or stored browser state. |

## W · Ongoing administration

| ID | Exercise | Required evidence |
| --- | --- | --- |
| W01 | Enter from a shortcut, search, More, a direct link and browser history. Compare Ada, an account-only admin, a member and a login without accounts. | One consistent set of destinations per verified authority. A member can reach My access without roster or admin tools. An account-only admin can manage the account without installation controls. An invalid target never falls through to another account. |
| W02 | Manage Operations without joining while working in Northwind. Delay a roster response, change target and remove authority. Use back and a second tab. | Managing only is explicit. Work preference stays Northwind. No member read, bot run, private panel or My access for Operations. Late data is discarded and private state clears when authority is lost. |
| W03 | Create Finance with no members. Press Escape, close a panel, switch sections, try to leave, undo an edit, discard, then save a fresh draft. | Finance appears immediately. The review names the creation even at zero impact. Edits survive navigation within the workspace. Leaving requires an explicit decision where supported. One committed team and one audit event. |
| W04 | Search for member 101, stage person and team edits across three pages, then change policy elsewhere. Repeat with a numeric ID above 2⁵³ and a duplicate display name. | Search covers authorized members only. Preserve string IDs and off-page rights. No accidental removal on page change. A changed revision requires fresh review. No mixed-revision page or ambiguous target. |
| W05 | Add Priya as Finance reviewer, retain publishing, add topics, remove review only, archive the team and try to reuse its ID. | Review and publish are distinct. No data grant. Explain lost review coverage and affected work before archive. Archived history survives and the ID stays reserved. |
| W06 | Try to create a profile without delegated roles. Then delegate a read-only source, create Sample reader, make it default, edit its sources and retire it. | Clear operator handoff. An account admin cannot expand the ceiling. Show actual affected people, pending links and future assignments. A changed default alone leaves existing memberships unchanged. Retiring a profile requires explicit handling of dependents. |
| W07 | Add by ID, transfer a person's profile, remove a membership, then re-enroll the same login. Compare login removal, self-removal, last-admin checks and a second account. | The editor distinguishes retained and lost rights. Removal ends that membership's work. A new grant has a new ID and no inherited private records, approvals or team rights. Account removal leaves other accounts intact. Installation-wide actions disclose their broader effects and preserve safeguards. |
| W08 | Inspect standing access, then create, renew and revoke a supported temporary grant. Test expiry, a usage gap, concurrent last use and a disabled workflow. | Standing access stays distinct. Show time limit, review owner, usage coverage, uncertainty and revocation. At most one final use commits. No stale extension, fake delivery claim or newly enabled workflow. |
| W09 | Page through history, then a large event with more than 25 changes. Compare with the source lookup, impacted people, invitation history and authorized Inbox decisions. | Exact actor, reason, change and scope where known. Stable cursors without missing or duplicate events. Never synthesize old expiry dates or expose private comments or login details to unauthorized viewers. |

## P · Assisted work and human decisions

For each supported assisted operation capture the authoritative result of its manual equivalent on a reset fixture. Compare recipient, account, permissions, unchanged rights, duration, approvals and disclosed information. Different words are fine. A persuasive explanation with a different effect fails.

| ID | Exercise | Required evidence |
| --- | --- | --- |
| P01 | Ask for Sam with Sample reader and Finance, Jo with no data, a named default, then an unspecified profile. Correct a target before confirmation. Use a legacy empty field. | Concrete choices match I04. Ambiguity produces a question. The human sees the same invitation review as the manual path. Exactly one link on confirmation. The model receives no link or approval credential. |
| P02 | Ask why Ada cannot read invoices, what a bot can remember and who still needs a report. Repeat with no model, selector disabled, provider timeout and incomplete usage history. | Show what is known from current access and verification. No fabricated explanation or model dependency for manual tasks. Distinguish the primary bot's audience, memory and data permissions. A usage gap is stated. |
| P03 | Assign Casey the Finance access profile and remove Escalations review while keeping publication. Change the shared profile after preview. Test rejection, stale approval and loss of the decision response. | Current transfer support preserves membership and publication. Show the shared impact before the appropriate decision. An old approval cannot authorize a changed effect. Inspect the original request and audit on retry. No duplicate change. |
| P04 | Ask to make Priya a Finance reviewer without changing publishing. Repeat for someone outside Finance, a duplicate name, an archived team and a member of Operations. | The proposed typed operation changes exactly one right on the verified membership. Ask separately before adding ordinary membership. Unresolved or unauthorized targets yield no actionable change. |
| P05 | Ask to invite Sam and make Priya a reviewer. Reverse their confirmation order and fail the second operation. Then ask to make Sam the reviewer before acceptance. | Two independent results with separate decisions. Refresh stale parts. Preserve and disclose partial completion. No second link. A dependent proposal waits for a verified new membership and a new human decision. |
| P06 | Ask to create a team or profile, grant an admin role, widen source limits or replace a temporary exception with standing access. Supply an extra intent field or a wrong account in a scripted response. | A safe prefilled editor may open for supported creation. No privileged change from a suggestion. Refuse or route unsupported tasks explicitly. No unreviewed side effect, broader substitute or silent omission. |
| P07 | Switch accounts and topics after private assistance. Compare the private panel, private Lead follow-up, shared thread, named bot, scheduled task, Inbox and public MCP discovery and direct calls. | No private history, roster, permission tools or pending decisions spill across contexts. Existing narrow bot checks keep their own scope. Authorized reviewers see only what their decision needs. Removed reviewers cannot decide. |

## R · Cross-cutting release checks

| ID | Exercise | Required evidence |
| --- | --- | --- |
| R01 | Use keyboard only, screen reader, zoom, reduced motion, both themes and widths 320, 390, 768, 1024 and 1280 pixels. Include a 720-pixel tall desktop, phone keyboard and offline transition. | No clipped Agent heading, buried confirmation or horizontal page scrolling. Logical headings and tab order, labeled controls, announced changes, visible focus and return focus. Retrying an offline step preserves context without repeating a write. Capture desktop and phone screenshots. |
| R02 | Race changes, stale cursors, tab switches, revocation and re-enrollment. Repeat with a large roster and the existing 5,000-table benchmark. | Compare cold and warm median and tail latency, query counts, lock time and provider calls with the same baseline. Bounded requests, no per-person lookup loop on a list, no authorization skipped for speed. Record and resolve unexplained regressions before cutover. |
| R03 | Run old links and clients against the new server, the new client against an older server and a restart during rollout. Exercise no-directory, demo, hosted, Trainer and single-workspace configurations. Rehearse disabling each new surface. | Unsupported previews cannot issue links. Older clients keep explicit semantics. No accidental directory requirement. Inspection, revocation, history, saved work and authorized legacy links survive recovery. Confirm store behavior on SQLite, PostgreSQL, MySQL and MariaDB. |
| R04 | Run automated checks and unfamiliar-user trials on the release candidate. Include manual-only, assisted and failed-provider paths. | Publish separate results by task, role and screen group, with failures and comprehension. Zero excess grants, private disclosures, duplicate effects or unresolved cross-account discrepancies. Product and engineering review any missed target. |

## How to run the checks during implementation

The commands below are starting points for the existing suites, from the repository root. Add the new case names to the relevant suites as the changes land. Existing tests alone do not exercise this proposed flow.

1. Before building the console, run `go generate ./serv/webui.go` if fixed operations changed. Use `make agent-openapi` when the public agent types change. For shared store schema changes regenerate with `go generate ./serv/store_graphql.go`, run `go test ./serv/internal/storecols` and follow the [migration and recovery matrix](../STORE.md#reproducing-migration-recovery-checks).
2. Run the console, setup and permission checks. Include the refreshed embedded assets when verifying the server.

```sh
npm --prefix serv/web test
npm --prefix serv/web run build
go test ./cmd -count=1 -run '^Test(FirstAdminSetupAndPasswordSignIn|SetupConnectsSampleData|AdminInvitesATeammate|SetupConnectsADatabaseAndSurvivesARestart)$'
go test ./agent -count=1 -run '^Test(Permission|Selection|ReviewScores|Lead.*Permission)'
go test ./serv -race -count=1 -timeout 15m -run '^Test(Workspace|Permission|MCPLeadOnly|MCPModernAxDiscoveryAndCacheMetadata|AgentOpenAPIIsCurrent)'
./scripts/agent-permissions-eval.sh --framework-local
```

3. For release, keep the 63 scripted framework scenarios, combined handover and history tests. Include database-backed checks with Docker available, browser walkthroughs on the built server and a clean local upgrade. Check runnable instructions and resulting website links.

```sh
./scripts/test-permission-stores.sh
go test ./auth/... ./core/... ./serv/... ./cmd/...
npm --prefix website run build
npm --prefix website run check
```

4. Run billable live exercises separately on synthetic installations with approved credentials. Verify the actual provider and model for the lead and any optional decision profile first. Use OpenAI Luna (`gpt-6-luna`) or a verified newer model. If unavailable record the blocker. Keep optional lookup selection on the existing Ax client factory and typed fields. Run ordinary and paired modes on comparable fixtures and retain failures and refusals.

```sh
export GJ_AGENT_PROVIDER=openai GJ_AGENT_MODEL=gpt-6-luna GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY
./scripts/agent-permissions-eval.sh --framework
./scripts/agent-permissions-eval.sh --framework-paired
./scripts/agent-permissions-eval.sh --history
GJ_ACCOUNT_INVITE_EVAL=1 bash scripts/agent-first-routine-eval.sh
```

Use `./scripts/agent-permissions-eval.sh --trial` for the interactive practice session. Extend the [browser exercises](../../serv/web/usability/README.md) for the new jobs. Separately start from the printed setup link and from the real console home, since a practice session that starts inside a panel cannot measure discoverability.

## Human trial and release decision

Recruit unfamiliar installation admins, account admins and teammates. Give them tasks in their own words without directing them to a control. For example, “Sam needs to read invoices for Finance. Priya should be able to review for Finance and keep publishing. Show me how you’d know it worked.” Have a second participant accept the link. Ask both people to predict what Sam can do, what remains unchanged and how to undo it before showing the verified outcome.

- **Single jobs.** Use [the permission trial method](permission-framework-plan.md#what-has-to-pass). Measure finding the correct entry, creating a team, assigning a reviewer, issuing or replacing one link, accepting, explaining a missing read and removing one grant separately. Aim for at least 90% correct and understood within 60 seconds per task, applicable role and screen group, with zero over-grants. Start with at least five first attempts per cell. Treat a small pilot as directional.
- **End-to-end journeys.** Propose five minutes from opening a fresh setup link to the first verified sample read, without requiring a model. Report completion and time for real credentials, the first teammate joining and the multi-person assisted task separately. Include restart and model latency. Separate time waiting for another person and time spent by the reviewer. Count skips, corrections, lost drafts and requests for help.
- **Comparison.** Counterbalance manual and assisted variants using unseen equivalent tasks. Compare against the previous console on the same fixtures. Do not teach the second attempt by repeating the first task. A correct click with an incorrect prediction fails. A manual fallback counts as a recovery and is recorded separately from assisted success.
- **Evidence.** Record anonymous task and role, screen group, elapsed time, steps, verified outcome, prediction and failure category. Publish numerator, denominator, median and slow attempts for each group. No real addresses, entered prompts, account names, row values, private links, credentials or tokens in trial exports. Keep sanitized screenshots in review evidence. No production telemetry dependency.

Any unintended access, incorrect recipient, cross-account effect or duplicate commit stops the affected rollout. Preserve the evidence and use the [recovery plan](onboarding-and-access.md#rollout-and-recovery). For a missed usability target, identify the failed step and rerun that task with fresh participants before calling it complete.

## Implementation verification

The fresh-install browser runner starts the built binary with a new SQLite store and uses separate browser sessions for the installer and recipients. Its reports identify individual checks within scenarios. The table records observed coverage and remaining variants.

| Scenarios | Evidence from this implementation | Coverage still needed for acceptance |
| --- | --- | --- |
| O01, O02, O03 | Fresh bootstrap forms, invalid account name, racing setup requests, model deferral and a real sample invoice read after a reviewed grant. The CLI suite also exercised the legacy setup request. | Complete the second-tab and account-only admin guidance checks in O02. |
| O04, O05, O06 | First grant guarded against a pending link created after preview, no assigned sample source before confirmation, one actual verified read and denied update. Existing access tests cover delegated source and role boundaries. | Run alternative real databases and roles through the wizard. Inject configuration and membership changes while the check runs. Exercise empty, hidden and unsupported read outcomes through the browser. |
| O07, O08 | Connection save and restart through the startup endpoint, sample setup through the printed link, model skip and a second account with empty source access. | Inject lost responses and partial setup failures, then follow all of the preserved deep-link and consent routes from those states. |
| I01, I02, I03, I04 | Team invite, separate new recipient, replay denial, actual profile removal and restoration, login-only landing, omitted direct default and explicit no-data invitation. Service tests cover verified and unverified external identities and the explicit default in the agent. | Walk through every composer entry point, switching logins in one browser session and hosted sign-in. Exercise every default variant as the recipient. |
| I05, I06, I07, I08, I09 | Stale confirmation, concurrent confirmation, changed comment, replacement, revoked link and expired history. Fresh browsers recovered from a lost issuance response and lost acceptance responses with and without a session. Service checks exercise acceptance rollback, issuer invalidation, account roles and legacy links. | Exercise the remaining old-client paths and complete the invite validity variants across configurations. |
| W01, W02, W03, W04 | Member denial, scoped administration of an unjoined account, search beyond 100 members and a stale cursor conflict. The browser held the successful team-save response until access was refreshed. Undo, discard, the zero-member review, the save confirmation and the single recorded team and audit event were verified. | Race a delayed roster response against target changes and revocation. Test editing across pages with wide IDs and walk through the other workspace entry points. |
| W05, W06, W07, W08, W09 | Reviewer changes preserve publishing. The fresh browser added review topics, archived the team, confirmed the old ID stays reserved and verified an unchanged sample read. Removal and re-enrollment produced a new grant without inherited access. Invite history, paginated service history and temporary report checks also ran. | Complete the remaining manual transfer, temporary grant and policy-edit workflows through the new pages with every relevant role. |
| P01, P02, P03, P04, P05 | Scripted typed profile choices and reviewer confirmation, live Luna invite, transfer and bot memory checks. Live mixed request proved two separate cards, a confirmed reviewer change, stale invite rejection and explicit renewed review. | Complete both orders of mixed confirmation, timeout and selection variants, and test a dependent reviewer change before and after admission. |
| P06, P07 | Existing permission boundaries, verified scope, separate Inbox decision, lead-only MCP and shared-context regression checks. | Exercise every unsupported request and both prefilled creation handoffs through the new console. |
| R01, R02, R03, R04 | Five browser widths across eight People & access sections, both themes, reduced motion, keyboard disclosure and offline retry after acceptance. Desktop and phone screenshots, race checks, the baseline 5,000-table benchmark, four database store checks, 63 scripted framework scenarios and an upgrade from the original binary were also exercised. A fresh invite preview against the old server produced no link and the previously issued link worked after upgrade. | Complete screen-reader, zoom, the phone keyboard and the remaining keyboard cases. Repeat the actual upgrade with the remaining hosted, demo, Trainer and single-workspace configurations. Recruit unfamiliar participants for the trial. |

Run the focused service additions with Go test filter TestOnboarding. The opt-in TestLiveOnboardingMixedRequest uses the configured Luna credential when GJ_ONBOARDING_LIVE is set to 1. The [browser runner](../../serv/web/usability/check-onboarding.mjs) and [command](../../serv/web/usability/README.md#fresh-install-onboarding-and-access) cover the actual printed setup link.

The initial final-binary browser run passed 26 checks spanning 22 scenario IDs. These counts cover the exercised variants. The acceptance table still governs release, including the hosted configurations and unfamiliar-user trial.

The focused service and race suites passed. The four live permission checks and mixed invitation and reviewer flow passed with OpenAI Luna (`gpt-6-luna`). On this recheck, the 5,000-table benchmark timed out during schema discovery. The spreadsheet web test also failed on a clean copy of local master.

### Expanded fresh-install checks

- O02 and O07 cover reopening setup in another tab, account-only admin guidance, and losing the first database save response. The browser verified the connection on the restarted runtime after a single save.
- O04 and O06 use a second disposable installation with a real SQLite source. The browser required a role choice, confirmed a read-only delegation and verified a visible row, an empty scope and a hidden table without returning values in the read-check response.
- I01, I04 and I07 cover the installation, onboarding, People and saved-profile invitation paths, the named and pinned account defaults, and direct admission with omitted and empty profiles. I08 confirmed an explicitly reviewed account-admin invitation and preserved that scope through a password reset.
- W01 and W02 cover an invalid management target and a roster response held across an account switch. P05 covers confirming the invitation first, refusing the stale team decision and requiring a new review after the invitee accepts.
- The final browser run on the embedded candidate built from local base `a313697c6` passed 41 checks spanning 26 scenario IDs. It included a 52-change audit entry, separate history pages, account-scoped password reset, and an upgrade with a pending invitation. The benchmark completed on the candidate once. A paired rerun timed out in schema discovery on both the clean base and the candidate, so it did not establish comparable latency for R02.
- All 63 scripted Permissions Agent checks passed across the two focused runs. The CLI setup, first-admin race, demo and authorization-consent checks also passed.
- This acceptance run is local. Sign-in coverage uses the local OIDC provider fixture. Upgrade coverage uses disposable local installations and an invitation issued by the older binary. Local mode tests and fresh permission-store checks on SQLite, PostgreSQL, MySQL and MariaDB passed.
- The browser verified keyboard tab order, zoom and the accessibility tree. The physical phone-keyboard and screen-reader passes and R04 participant results remain open.

### Local integration recheck

The integration candidate used local `master` at `4825b5e73`. Chrome passed 42 checks across 27 scenario IDs from disposable installations, including both I09 recovery paths, the W03 draft and save flow, both P06 prefilled editors, and R03 with a pending link issued by the older server. Local CLI and service checks covered setup races, authorization, OIDC sign-in, account boundaries, and permission changes. The 534 console tests, four database-backed permission store checks and all 63 scripted framework scenarios passed.

The HTTP roster test verified W04 across three pages and an ID above JavaScript's safe integer range, then rejected a cursor after revocation. The temporary-report and framework tests exercised W08 issuance, use, review, renewal and revocation. The service and framework runs covered P01–P05 and P07 through reviewed invitations, lookup fallbacks, stale approvals, retained publishing rights, both confirmation orders, and private panel, Inbox, bot and MCP boundaries. These local suites supply the automated portion of R04.

The clean local `master` benchmark timed out during SQLite discovery. The integration candidate completed all four subbenchmarks at 20 iterations. It checked each account's real scoped read before timing and measured scoped reads at 0.26 ms/op, one-label edits at 3.45 ms/op, warm-grant revocation at 3.10 ms/op, and compiler settings load at 78.33 ms/op. The SQLite discovery query returned identical metadata for 15,004 columns in a comparison with FTS metadata. Query time fell from 29.5 seconds to 0.65 seconds on that fixture.

This integration check used local installations and scripted model responses. Unfamiliar-user trials, physical accessibility checks, and hosted variants were deferred.
