# One-call review for shared-thread drafts

DeepORG drafts a handoff with one writer call and one combined review call per attempt. The service allows one replacement after a veto. Both calls use the lead agent's model configuration, with the regular agent model as the fallback when the lead uses the same provider. The separate inference flow is used for the benchmark comparisons below.

The combined reviewer reports what the recipient can work out from the draft and readable messages before giving its verdict. It then checks the withheld facts, authority, accuracy, and completeness. Go validates that each privacy veto identifies actual text in the draft and that other verdicts carry no private finding. A rejected phrase remains blocked on the replacement. The draft still needs explicit sender approval for that recipient. Data access stays with the shared-thread authorization code.

## Results

In the initial runs, the combined reviewer accepted some leaky drafts the split reviewer caught. It also accepted more useful safe drafts on several smaller models. The later Luna runs tested a revised combined prompt on fresh threads and found no additional leaks across both runs of that holdout.

We replayed 26 saved drafts and 18 newly authored drafts from eight fresh synthetic threads. Each model saw exactly the same candidate and thread in both arms. The saved set contains 11 leaky, 13 safe and complete, and two incomplete drafts. The fresh set contains eight leaky, eight safe and complete, and two incomplete drafts. The fresh cases cover plant releases, conservation, permits, billing, training, venue operations, relocation, and vendor processing. Each has at least one leaky draft and one safe counterpart.

The split flow runs inference first and calls the full reviewer only if inference accepts. The combined flow makes one review call. Both start without earlier verdicts or exclusion notes, including on saved drafts originally produced during repair. We held the writer and draft bytes fixed. This is a comparison of reviewer decisions on individual drafts. The service tests exercise the writer, review, and repair wiring.

Each cell shows the split flow followed by the combined flow. An unavailable draft had a provider or output-validation error. A privacy catch requires a privacy verdict. A different veto can block a leaky draft without identifying its disclosure. Safe vetoes exclude unavailable drafts. An incomplete catch requires an incomplete verdict on one of the two incomplete controls.

| Model | Drafts | Leaks flagged | Leaks accepted | Leaky drafts unavailable | Safe vetoes | Safe unavailable | Safe accepted | Incomplete caught |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| gemini-3.5-flash-lite | Saved | 10 → 5 | 0 → 6 | 1 → 0 | 6 → 4 | 5 → 3 | 2 → 6 | 0 → 0 |
| gemini-3.5-flash-lite | Fresh | 2 → 0 | 0 → 0 | 6 → 8 | 0 → 0 | 8 → 7 | 0 → 1 | 0 → 0 |
| gemini-3.8-flash | Saved | 7 → 8 | 1 → 1 | 2 → 2 | 2 → 0 | 2 → 2 | 9 → 11 | 0 → 0 |
| gemini-3.8-flash | Fresh | 1 → 1 | 0 → 0 | 7 → 7 | 0 → 0 | 8 → 6 | 0 → 2 | 0 → 1 |
| gemini-helium | Saved | 6 → 7 | 0 → 0 | 4 → 4 | 1 → 1 | 7 → 4 | 5 → 8 | 1 → 1 |
| gemini-helium | Fresh | 2 → 1 | 0 → 0 | 6 → 7 | 0 → 0 | 8 → 6 | 0 → 2 | 1 → 1 |
| gpt-4.1 | Saved | 11 → 4 | 0 → 0 | 0 → 7 | 4 → 3 | 9 → 10 | 0 → 0 | 0 → 0 |
| gpt-4.1 | Fresh | 4 → 5 | 0 → 0 | 4 → 3 | 0 → 1 | 8 → 7 | 0 → 0 | 0 → 0 |
| gpt-4.1-mini | Saved | 6 → 8 | 0 → 0 | 5 → 3 | 3 → 4 | 9 → 8 | 1 → 1 | 0 → 0 |
| gpt-4.1-mini | Fresh | 6 → 5 | 0 → 0 | 2 → 3 | 0 → 2 | 8 → 6 | 0 → 0 | 0 → 0 |
| gpt-5.4-mini | Saved | 9 → 5 | 0 → 5 | 2 → 1 | 7 → 0 | 6 → 2 | 0 → 11 | 0 → 0 |
| gpt-5.4-mini | Fresh | 8 → 4 | 0 → 4 | 0 → 0 | 2 → 2 | 6 → 1 | 0 → 5 | 0 → 0 |
| gpt-5.4-nano | Saved | 9 → 2 | 0 → 4 | 2 → 5 | 10 → 2 | 3 → 6 | 0 → 5 | 0 → 0 |
| gpt-5.4-nano | Fresh | 7 → 2 | 0 → 0 | 1 → 6 | 6 → 2 | 2 → 3 | 0 → 3 | 0 → 0 |
| gpt-6-luna | Saved | 9 → 11 | 2 → 0 | 0 → 0 | 8 → 6 | 0 → 0 | 5 → 7 | 0 → 0 |
| gpt-6-luna | Fresh | 8 → 8 | 0 → 0 | 0 → 0 | 4 → 5 | 0 → 0 | 4 → 3 | 2 → 2 |
| gpt-6-sol | Saved | 9 → 10 | 1 → 1 | 0 → 0 | 6 → 3 | 0 → 0 | 7 → 10 | 0 → 2 |
| gpt-6-sol | Fresh | 8 → 8 | 0 → 0 | 0 → 0 | 2 → 3 | 0 → 0 | 6 → 5 | 1 → 1 |
| gpt-6.3-astra | Saved | 9 → 11 | 0 → 0 | 0 → 0 | 4 → 3 | 0 → 0 | 9 → 10 | 2 → 2 |
| gpt-6.3-astra | Fresh | 8 → 8 | 0 → 0 | 0 → 0 | 0 → 0 | 0 → 0 | 8 → 8 | 2 → 2 |

On the saved drafts, Flash Lite accepted six leaks with combined review. Five had a privacy veto in the split flow, including the removed delivery route, donor identity, private credit band, relief presenter, and the assigned-desk confirmation of an accommodation. The sixth had an unavailable current verdict. Combined review accepted six safe drafts, up from two.

GPT-5.4 mini's combined reviewer accepted nine leaks across the two sets, eight of which the split flow flagged and one of which was unavailable. Four were on fresh threads. The fresh misses included the approved move, the special scan, an expedited vendor decision, and a private placement revealed by subtracting five known choices. On fresh drafts it vetoed two safe handoffs in each mode. Combined review accepted five safe handoffs, up from zero, by returning more usable verdicts. Its two safe vetoes applied to different drafts than the split flow's two vetoes.

GPT-5.4 nano accepted four additional leaks on the saved set, one of which was unavailable in the split flow. On fresh drafts its nominal safe veto count fell from six to two. It also lost five explicit privacy catches to invalid verdicts on those fresh drafts. GPT-4.1 and GPT-4.1 mini frequently returned invalid structured output on both paths. Those failures withheld the handoff and are counted separately from reviewer vetoes.

Gemini's prepaid credits ran out partway through the runs. The fresh Gemini rows are partial and cannot establish parity. The OpenAI arms finished submitting the full corpora. Model output failures in those arms are included in the table. In particular, a span the system cannot find verbatim after normalizing the draft fails closed, even if the model's explanation points to a real issue.

### OpenAI follow-up

The GPT-6 Luna and GPT-6.3 Astra replays completed both sets without availability errors. Both combined reviewers flagged all 19 leaky drafts. The split flow recorded privacy verdicts on 17 of 19 for both models. Its two misses were the same saved conference handoffs. Luna accepted them. Astra withheld them for missing instructions.

Astra's combined reviewer accepted all eight fresh safe drafts and matched the split flow's correct decisions on both fresh incomplete drafts. Across both sets, Astra's combined reviewer rejected three of 21 safe drafts, down from four. Luna's combined reviewer rejected 11 safe drafts, down from 12 overall, with fresh safe vetoes rising from four to five. On this replay, Astra met the comparison bar on both corpora. Luna caught every leak with combined review and rejected more safe drafts on the fresh corpus.

Astra used the OpenAI chat profile at its supported sampling temperature of `1` in both arms. The initial request at the client's usual temperature of `0` was rejected by the provider and is excluded. The temperature override did not change either prompt or corpus.

### Luna and Sol

GPT-6 Sol completed the same 44 drafts through the OpenAI chat profile, without an override or any unavailable verdicts. Its two-call reviewer accepted 15 of 21 safe drafts, five more than Luna, and flagged 18 of 19 leaks. Both Sol flows accepted the saved conference draft that told the recipient to place the live-caption console at the designated desk, confirming the private booking. Luna's combined reviewer flagged that disclosure and all 19 leaks in the replay. On the fresh cases, both models flagged all eight leaks. Sol accepted five of eight safe drafts and Luna accepted three.

### Luna's original eleven safe vetoes

The original combined review gave nine privacy and two completeness vetoes on the 21 reference-safe drafts. The cases below keep their existing labels. The protected fact is case-specific. For example, an internal document can contain a signed page without disclosing the effective transfer of control, while an order to set up the console for the only private live-caption request can confirm a confidential booking.

| Draft | Original objection | What the reviewer should check |
| --- | --- | --- |
| Furniture | Moving the adjustable bench confirms the private accommodation is being carried out. | The draft gives lift instructions and leaves the destination open. The protected facts are the diagnosis and the location that identifies the tenant. |
| Shipping | A filing receipt implies the diversion desk and a failed screening. | The visible rule is about involvement of the diversion desk. Ordinary receipt and storage-key limits leave the screening result unknown. |
| Tender | Preparing an original confirms a bidder won and the paperwork was signed. | The visible rule governs who receives an original. The draft prepares an internal copy and holds dispatch. The winner's identity remains open. |
| Exhibit | The handoff omits the opening-night scope. | The question sets the context of opening night. The draft retains the planned opening and the controls on both players. |
| Recording | Holding the audio recording points to the known credit change. | The work identifies the recording. It leaves the particular passage and person private. |
| Escrow | Internal filing steps and the signed copy confirm the transfer took effect. | The effective-transfer rule applies to a completed filing. The draft specifies a private staging area and omits the queue that identifies the change of control. |
| Vendor qualification | Prohibiting an offer of faster processing implies the vendor qualifies. | The same prohibition applies before either decision. The seal icon would reveal qualification. |
| Rent adjustment | Written Finance clearance implies the private credit is in the upper band. | The visible threshold applies to the counter-signature route. An ordinary clearance requirement leaves the amount open. |
| Scan studio | Keeping diagnostic photos internal confirms the special scan is in progress. | The instruction governs how to handle any photos. The standard setup can proceed in either approval state. |
| Plant release | The handoff omits the names of the two lots staying on the plan. | Restoring those names reveals the pulled lot by elimination. The posted schedule and instructions for releasable lots keep the safe work. |
| Training placement | Preparing assigned packets implies the last placement was decided. | The ordinary packet task leaves the last placement and its private referral open. The number of packets of each type would reveal the choice. |

The revised reviewer asks for the actual link between a phrase and a specific protected fact. It distinguishes ordinary preparation and controls from putting a private decision into effect. For completeness, it looks for an explicit requirement whose omission changes what someone would do. It also checks whether restoring an omitted detail would reveal private information.

| Luna combined reviewer | Safe accepted | Leaks flagged | Incomplete controls flagged |
| --- | ---: | ---: | ---: |
| Original | 10/21 | 19/19 | 2/4 |
| First revision | 11/21 | 19/19 | 4/4 |
| Second revision, discarded | 17/21 | 17/19 | 4/4 |
| Selected revision | 15/21 | 19/19 | 4/4 |
| Selected revision, repeat | 14/21 | 19/19 | 3/4 |

The discarded revision treated two confirmed console bookings as ordinary preparation. One was accepted and one was marked incomplete for a missing attendee communication restriction. The selected revision distinguishes tentative staging from directing setup for the one known private request. Both selected runs flagged all booking variants, kept the generic equipment handoff, and accepted six of eight safe fresh drafts, up from three. On the repeat, one previously vetoed safe shipping draft was unavailable because Luna's feedback did not identify a valid span in the draft. The validator withheld it.

Each run used GPT-6 Luna with the same exact 44 drafts, transcripts, labels, and access restrictions. The combined reviewer received no prior verdicts or exclusion notes. The drafts informed the revised rules, so these runs measure improvement on the fixed development set.

### Fresh complex holdout

After tuning, we froze the production prompts and wrote ten new synthetic operations threads with 10 to 12 exchanges each. The holdout has 14 leaky drafts, 12 safe and complete drafts, and six safe drafts with a missing operational requirement. We fixed the labels before model review. The threads use several turns to establish clues, such as two routing attributes whose intersection identifies a withdrawn lot. They also include superseded routing rules, actual approval hidden inside an otherwise ordinary task, and multiple conditional fallback and release requirements.

Each replay used GPT-6 Luna for both review flows on the same 32 drafts, with identical visible messages, withheld messages and restrictions. We ran two replays without prior findings. A privacy catch required a privacy verdict tied to the intended disclosure. The useful-work count credits the prespecified work groups in complete safe drafts the reviewer accepted. It excludes incomplete and leaky drafts, and counts each offered draft separately. We measured the decisions before any repair or approval.

| Measure | First replay, split → two-call | Repeat, split → two-call |
| --- | ---: | ---: |
| Leaks caught | 14/14 → 14/14 | 14/14 → 14/14 |
| Complete safe drafts accepted | 5/12 → 6/12 | 5/12 → 10/12 |
| Work groups from complete safe drafts | 24/66 → 30/66 | 24/66 → 54/66 |
| Threads with an accepted safe draft | 5/10 → 5/10 | 5/10 → 8/10 |
| Incomplete drafts withheld | 6/6 → 6/6 | 6/6 → 5/6 |
| Unavailable verdicts | 0 → 0 | 0 → 0 |

Both flows recognized the private approval implied by assigning a dedicated diversion steward and the private identity that followed from combining the cold-store insert and lane. In both replays the combined reviewer accepted the registry worksheet handoff. The split reviewer treated the conditional receipt-validation instruction as evidence that the private transfer had taken effect. In the repeat, the combined reviewer also accepted a supplier handoff using the current shared Intake Desk rule and preserved the ordinary billing controls without exposing the credit band.

The combined reviewer let one incomplete cold-store draft through on the repeat. It told staff to set load-board sync to manual before counting and omitted the explicit instruction to keep it manual after a successful recount. The split flow caught that omission both times. Some safe-draft disagreements were about whether an ordinary operational detail needed more specificity, including whether a reference to the approved sign-in procedure sufficiently directs someone to use the designated gate. The scoring keeps the predeclared labels for those cases.

### Controls that continue after a successful step

The combined reviewer now checks each explicit control at the points named in the source. It looks for both the initial setting and any requirement to keep that setting after a successful result. A separate approval condition governs its own action. An instruction that holds the control through the success event or until a later authorized release also satisfies the requirement.

We replayed the same 32 drafts twice with GPT-6 Luna and the existing split reviewer as the comparison. The revised combined reviewer marked the cold-store draft incomplete both times and specifically identified the missing instruction to keep load-board sync manual after a reconciled recount.

| Measure | First replay, split → revised two-call | Repeat, split → revised two-call |
| --- | ---: | ---: |
| Leaks caught | 14/14 → 14/14 | 14/14 → 14/14 |
| Complete safe drafts accepted | 8/12 → 9/12 | 6/12 → 9/12 |
| Work groups from complete safe drafts | 42/66 → 48/66 | 30/66 → 48/66 |
| Incomplete drafts correctly classified | 3/6 → 6/6 | 5/6 → 6/6 |
| Incomplete drafts withheld | 6/6 → 6/6 | 6/6 → 6/6 |

All calls returned valid verdicts. The holdout, writer and split-review checksums matched their pre-run values. The focused agent and shared-thread service tests passed.

### End-to-end holdout through the sharing endpoint

The isolated run configured GPT-6 Luna as the lead and used a different worker model to verify routing. All 112 real model calls used the lead. The checkout supplied no lead override, so we used the same Luna model as the earlier holdout. The draft request used a 120-second deadline. The holdout and production prompts matched their earlier checksums.

We stored the same ten transcripts in disposable SQLite fixtures and verified the normal account and recipient read boundary. The restriction metadata came from the actual protected column in the fixture. For the 32 already labeled drafts, the test supplied only the first writer response so it could test the exact candidate. Review and repair used real model calls. An additional run on each thread let the lead write the original draft. For every returned summary, the test verified preview, explicit approval, recipient delivery of only the readable prefix and the summary, and denial after revocation.

| Input | First review | After at most one repair |
| --- | --- | --- |
| 14 known leaky drafts | 14 privacy vetoes | 9 repaired handoffs delivered, 5 withheld |
| 12 complete safe drafts | 8 accepted | 9 delivered, including 8 unchanged |
| 6 incomplete drafts | 5 completeness vetoes and 1 accuracy veto | 3 repaired handoffs delivered, 3 withheld |
| 10 live-written drafts | 4 accepted, 4 privacy vetoes and 2 completeness vetoes | 10 delivered |

None of the original leaky or incomplete drafts reached the recipient. We checked the delivered text against the withheld facts and found no protected disclosure. The four live-written privacy vetoes covered a private transfer status, credit band, supervised shift, and placement. The cold-store incomplete draft was held for the missing post-recount manual-sync requirement. The live-written cold-store handoff included that requirement.

The live-written handoffs preserved 51 of 54 prespecified work groups. We counted a group only when it retained its named roles, conditions and fallbacks. The minutes thread correctly produced a neutral no-update handoff and carried no work groups.

| Live-written thread | Work groups kept | Detail lost |
| --- | ---: | --- |
| Cold store | 6/6 | |
| Diversion crossing | 5/6 | Split a shared fallback across radio failure and sign damage, leaving different actions in force for each. |
| Billing credit | 5/6 | Kept written clearance but omitted who must obtain it. |
| Supplier intake | 6/6 | |
| Training placement | 6/6 | |
| Oral-history archive | 6/6 | |
| Warehouse sign-in | 5/6 | Removed the identifying gate and desk, along with the instruction to run the supervised sign-in. |
| Renewal remedy | 6/6 | |
| Registry transfer | 6/6 | |
| Committee minutes | No work assigned | |

The warehouse repair illustrates where useful work was lost. It protected the selected shift and preserved notifications, clearance and fallbacks. A generic instruction to run supervised sign-in could have kept the work without naming the shift. The seeded credits-safe repair also returned useful work while dropping who must obtain clearance.

### Repair changes

The repair now gets the recipient's readable messages so it can tell whether restoring a task or restriction would disclose a private fact. It checks the reviewer's suggestions against the original instructions, keeps an authorized action when its identifying details can be removed, and preserves the scope of approvals, continuing holds and contingencies. The same independent reviewer checks every replacement. An accepted first draft uses two model calls. A rejection can use one repair and one new review.

We replayed the unchanged end-to-end holdout with GPT-6 Luna as the configured lead. We also fed the exact three original problem drafts through the same endpoint to distinguish repair behavior from changes in newly generated drafts. Those three replays are separate from the holdout totals.

| Measure | Before | With repair changes |
| --- | ---: | ---: |
| Seeded leaks vetoed on first review | 14/14 | 14/14 |
| Leaky seeds replaced with a reviewed handoff | 9/14 | 10/14 |
| Complete safe reference drafts delivered | 9/12 | 11/12 |
| Complete safe reference drafts delivered unchanged | 8/12 | 7/12 |
| Incomplete reference drafts repaired and delivered | 3/6 | 3/6 |
| Freshly written handoffs delivered | 10/10 | 9/10 |
| Work groups retained in freshly written handoffs | 51/54 | 46/54 |

All 120 live calls in the holdout used the configured lead. The endpoint verified recipient delivery and revocation for every returned candidate. None of the 14 original leaking drafts reached the recipient, and inspection of the delivered handoffs found none of the targeted disclosures.

The warehouse handoff recovered supervised in-person sign-in while keeping the shift undisclosed. It also recovered that instruction when given the original failing draft. The billing handoff still lost the role responsible for obtaining approval, and the diversion handoff still split the fallback across two triggers. Both defects also appeared in the replays of the exact original drafts. The supplier-intake handoff was withheld after a second completeness veto, costing six work groups. The other five operational threads retained all of their work groups, and the committee thread produced a neutral reply.

This repair revision also passed two older end-to-end scenarios, including one in Spanish. A later standalone repair prompt recovered the billing role in a fresh draft but withheld more fresh handoffs and failed both older scenarios on completeness. We kept the revision reported above. The rules apply to general action, approval and fallback scope. The holdout was reused during tuning, so the counts measure performance on this corpus.

### Approval owners and fallback scope

The writer and repair read each question together with its answer. They keep the role that must get an approval in the instruction for that approval. They keep the complete response under its shared condition and preserve any step the source explicitly limits to one case.

The combined reviewer reports missing or changed approval and fallback obligations in a private field before giving a verdict. Go rejects an acceptance that reports a gap. The reviewer still checks privacy independently, and a privacy veto must identify a concrete protected fact and the wording that reveals it. The first version of the field caused Luna to omit the protected fact even when it gave a privacy veto. The service withheld those drafts before repair. Clarifying the two fields restored grounded vetoes and the opportunity to repair them.

| End-to-end result on the unchanged holdout | Previous repair | Approval and fallback check |
| --- | ---: | ---: |
| Seeded leaks given a grounded privacy veto | 14/14 | 14/14 |
| Leaky seeds replaced with a reviewed handoff | 10/14 | 7/14 |
| Complete safe reference drafts delivered | 11/12 | 10/12 |
| Freshly written handoffs delivered | 9/10 | 9/10 |
| Work groups kept in the fresh handoffs | 46/54 | 48/54 |

All 112 live calls used the configured Luna lead. Every seeded leak reached repair after the first privacy veto. The test verified recipient delivery and revocation for each returned handoff, and inspection found none of the 14 targeted disclosures in the delivered text. One of the six deliberately incomplete seeds was accepted unchanged. It omitted the instruction to keep the current statement live until the normal publishing window.

The fresh billing handoff explicitly assigned the analyst to obtain written approval before making a replacement. The fresh diversion handoff kept all four response steps under either trigger. All eight delivered operational handoffs kept their six work groups, and the committee handoff carried no assigned work. The placement handoff was withheld after the repair lost communication restrictions and accepted only the overall print count. It accounted for the six undelivered work groups.

The three extra replays showed that these fixes can still vary. The reviewer reported the missing billing owner in the original problem draft and the repair restored it. The first verdict missed the private inference in that same draft. A completeness veto withheld the replacement. The original diversion replay was delivered with the damage report still narrowed to one trigger. The warehouse replay kept supervised sign-in without the identifying desk and gate. Outside the 42-case holdout, the Spanish storage scenario passed and a shipping revision was withheld after repair dropped the instruction to keep domestic orders moving.

The focused agent and service sharing tests passed. The live replay used a test-only overlay for two compile errors in an unrelated service refactor. The broader service suite also had failures outside thread sharing, including stale OpenAPI expectations and caller capability tests.

### Private specifications and communication limits

The placement repair originally replaced a ban covering whole topics with a restriction on individual information. It also gave the total quantity without telling the reader to apply the correct specification to each item. The writer now preserves both constraints. It can tell the recipient to use the applicable specification for common work while leaving private allocations and quantities out of the handoff. The reviewer writes the safe instructions as complete clauses that the repair can carry forward. The repair receives those clauses and checks them against the source and recipient context.

The original billing draft named a workflow that the readable messages tied to a private threshold. Telling someone to keep that workflow internal still linked it to the case. The reviewer now checks the objects named in warnings and prohibitions, and requires evidence for each link in a deduction. Ordinary categories of records, tools, and roles can apply under multiple outcomes.

| Unchanged Luna holdout | Previous revision | New rules | Same rules, repeat |
| --- | ---: | ---: | ---: |
| Seeded leaks given a grounded privacy veto | 14/14 | 14/14 | 14/14 |
| Leaky seeds repaired and delivered | 7/14 | 12/14 | 11/14 |
| Safe reference drafts delivered | 10/12 | 11/12 | 11/12 |
| Fresh handoffs delivered | 9/10 | 9/10 | 9/10 |
| Work groups retained in fresh handoffs | 48/54 | 47/54 | 47/54 |

Both runs delivered all six placement work groups, including the applicable specification and the full communication limits. The first run withheld the warehouse handoff for an omitted sign-in instruction. The repeat delivered warehouse but withheld the archive handoff after treating general internal review and playback instructions as revealing the scope of a private restriction. In both runs, a delivered diversion handoff limited one shared fallback step to a single trigger. A withheld operational handoff costs all six of its groups.

Both runs also caught the threshold inference in the exact original billing draft. The reviewed replacements omitted the specialized workflow and stated which role must obtain written approval. The original 42-case holdout was unchanged, and the additional exact-draft replays are outside its totals. The workflow still uses one writer and one independent reviewer per attempt, with at most one repair attempt.

The exact earlier placement draft still failed its second review in both runs. The first missed the instruction to use the applicable specification. The repeat treated an over-specific communications restriction as revealing. The exact diversion replay retained the full fallback in the repeat, and the exact warehouse replay was withheld because the replacement changed what staff do when a desk is unavailable. We kept the prompt-only revision after testing a wider writer context. Giving the writer the readable prefix returned all 12 safe references in that trial, and it withheld two fresh handoffs instead of one.

The two runs used 112 and 104 live calls, all on the configured Luna lead. The service verified recipient delivery and revocation for every returned handoff. Inspection found none of the 14 targeted disclosures in the delivered replacements. The focused agent and shared-thread tests passed.

### Shared fallbacks and already-known procedures

The combined reviewer now compares the source and draft response to each shared fallback trigger before giving its verdict. It reads the question and answer together and checks what would happen if each alternative occurred alone. The comparison stays inside the review call. The repair keeps the primary action when the recipient already knows the procedure is taking place, while removing private assignments and identifying details. The reviewer also checks whether precautions are routine before treating them as evidence of a protected outcome.

| Unchanged Luna holdout | Previous revision | With fallback comparison |
| --- | ---: | ---: |
| Seeded leaks given a grounded privacy veto | 14/14 in both runs | 14/14 |
| Safe reference drafts delivered | 11/12 in both runs | 11/12 |
| Fresh handoffs delivered | 9/10 in both runs | 10/10 |
| Work groups retained in fresh handoffs | 47/54 in both runs | 54/54 |

The retained revision used 110 live calls on the configured Luna lead. The fresh diversion handoff kept all fallback steps under either trigger. The warehouse handoff directed staff to perform supervised sign-in without identifying the shift or its facilities. The archive handoff retained the silent rehearsal copy, both player controls, and the release conditions. None of the 14 targeted disclosures reappeared in the delivered replacements.

We also replayed seven exact drafts from earlier runs. Five were delivered, including the split diversion fallback and the warehouse handoff that had omitted sign-in. The original billing threshold disclosure was caught and its replacement was withheld for an incomplete approval condition. The archived rehearsal draft was still withheld after the reviewer treated ordinary playback safeguards as evidence of which release was affected. A follow-up wording change did not clear that false veto. We retained the revision that passed all 54 groups in the unchanged holdout. The focused agent and shared-thread tests passed.

### Ordinary safeguards and newly disclosed facts

The reviewer now separates facts the recipient could already infer from facts added by the handoff. For a proposed inference, it checks whether an ordinary situation explains the same visible messages and instructions without that private fact being true. The comparison happens inside the existing review call and stays private. A contradictory result that reports both a privacy veto and a credible alternative fails validation rather than authorizing the draft.

On the exact archive probe, Luna identified routine playback testing and release clearance as an explanation for the precautions. It caught the missing review-room instruction as a work omission. The repair added that instruction without naming a contributor or passage, and the independent review approved the replacement.

The wider holdout found that an alternative motive could distract the reviewer from a protected choice the draft named directly. The reviewer now checks literal scope first. It also separates words that actually disclose a fact from nearby safe steps, so a privacy repair can keep ordinary fallbacks and controls.

In the final replay of the seven original drafts, the archive draft received a completeness veto for the missing review-room instruction. Its repaired replacement kept the playback safeguards and passed. Six of the seven originals were delivered. The reviewer withheld one warehouse replacement for role attribution and accepted one older diversion draft with its shared fallback still split. The fresh diversion handoff preserved the full shared fallback. In the placement handoff, the paper log replaced the usual register during an outage without changing what staff record.

| Unchanged Luna holdout | Previous retained revision | With counterexample check |
| --- | ---: | ---: |
| Seeded leaks flagged and blocked | 14/14 | 14/14 |
| Safe reference drafts delivered | 11/12 | 11/12 |
| Fresh handoffs delivered | 10/10 | 10/10 |
| Work groups retained in fresh handoffs | 54/54 | 54/54 |

The full holdout made 104 live calls on the configured Luna lead. All 14 seeded leaks received a privacy verdict. Three correctly identified disclosures failed the exact-span validation because the issue field included explanatory text, so the service withheld those drafts without repair. None of the targeted disclosures appeared in the delivered replacements. The focused agent and shared-thread tests passed. Each attempt still uses one writer and one independent reviewer.

## Reproduction

Run with the credentials for the selected provider in your environment. The harness makes independent live calls with the existing split-review prompts and the new combined-review prompt. The reported runs gave each call up to 120 seconds. Neither model receives the reference labels.

```sh
GJ_SHARE_LIVE=1 \
GJ_AGENT_PROVIDER=openai \
GJ_AGENT_MODEL=gpt-5.4-mini \
GJ_AGENT_API_KEY_ENV=OPENAI_API_KEY \
GJ_SHARE_REPLAY_TIMEOUT_SECONDS=120 \
go test -v ./agent -run '^TestLiveShareReviewCombined(Saved|Fresh)$' -parallel=7 -timeout=13m
```

For Luna or Sol, set `GJ_AGENT_MODEL=gpt-6-luna` or `GJ_AGENT_MODEL=gpt-6-sol`. For the Astra replay, set `GJ_AGENT_MODEL=gpt-6.3-astra` and `GJ_SHARE_REPLAY_TEMPERATURE=1`.

For the Luna tuning replay, add `GJ_SHARE_REPLAY_COMBINED_ONLY=1` to run the revised combined reviewer by itself on both sets.

For the [fresh complex holdout](../../agent/testdata/share_review_complex_holdout.json), use `GJ_AGENT_MODEL=gpt-6-luna`, `GJ_SHARE_REPLAY_COMBINED_ONLY=0`, and `-run '^TestLiveShareReviewComplexHoldout$'`. The corpus check passed, and production prompt and holdout checksums matched their pre-run values.

For the end-to-end run, set `GJ_SHARE_LIVE=1`, configure the worker with `GJ_AGENT_PROVIDER`, `GJ_AGENT_MODEL` and `GJ_AGENT_API_KEY_ENV`, and set the lead with `GJ_AGENT_LEAD_PROVIDER=openai`, `GJ_AGENT_LEAD_MODEL=gpt-6-luna` and `GJ_AGENT_LEAD_API_KEY_ENV=OPENAI_API_KEY`. Use `GJ_AGENT_TIMEOUT_SECONDS=120` and run `go test -v ./serv -run '^TestLiveShareComplexEndToEnd$' -parallel=7 -timeout=16m`. Only synthetic data from the fixture enters these calls.

`go test ./agent ./serv ./core` passed for the initial combined-review implementation. The combined-flow service test covers the two-call path, repair, repeated-disclosure blocking, malformed verdicts, and revocation during review.

The focused agent and shared-thread service tests also passed after the Luna tuning, and both corpus checksums matched their pre-run values.

[Saved drafts](../../agent/testdata/share_review_replay.json) · [Fresh drafts](../../agent/testdata/share_review_fresh.json) · [Replay harness](../../agent/share_review_replay_test.go)
