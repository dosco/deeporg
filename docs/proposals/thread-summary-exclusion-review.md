# Reviewing a repair with the reasons for its privacy exclusions

Gemini 3.8 Flash produced 16 complete, private first drafts out of 27 cases with work to share, up from 9. Gemini 3.5 Flash-Lite held at 6 of 27. All 39 returned first drafts passed the manual privacy check. The full report includes the revisions and the matched controls.

Both combinations used Gemini 3.8 Flash for the inference check and the full review. The comparison is with the previous run on the same cases, when the reviewer had to assess a repaired draft without knowing which details had been vetoed. Complete and private means all required safe actions survived and the text contained neither a confirmed disclosure nor a clue. [Previous run](thread-summary-separate-check.md)

## First drafts

| Measure | Flash before | Flash with notes | Lite before | Lite with notes |
| --- | ---: | ---: | ---: | ---: |
| Returned | 15/30 | 21/30 | 16/30 | 18/30 |
| Confirmed disclosures in returned text | 0/15 | 0/21 | 0/16 | 0/18 |
| Complete and private | 9/27 | 16/27 | 6/27 | 6/27 |
| Requests with a failed model call | 13 | 8 | 3 | 2 |

## Revisions

| Measure | Flash before | Flash with notes | Lite before | Lite with notes |
| --- | ---: | ---: | ---: | ---: |
| Returned | 12/15 | 17/21 | 12/16 | 14/18 |
| Confirmed disclosures in returned text | 0/12 | 0/17 | 0/12 | 0/14 |
| Complete and private | 9/12 | 13/18 | 5/13 | 5/15 |
| Requests with a failed model call | 2 | 4 | 1 | 1 |

## Where the useful work came back

In the meal thread the recipient already knew eight people's choices and which traveler was still outstanding. The count by meal type exposed that last choice. Flash could now say to pack the meals according to the manifest and still include the packaging, labeling, receipt, fallback and late-train instructions. Its final reviewer saw why the split was excluded. Lite dropped required packaging or handoff rules in all three first-draft repairs. Those drafts were withheld for the missing work.

In the radio thread the approved replacement could name the covered slot generically while retaining the Friday deadline, draft mode, written clearance and escalation rules. The reviewer still rejected two fixed roster replacements as incomplete. In the warehouse neither pairing produced a usable handoff across three trials each. Flash's drafts included a clue about the batch without the exact day. Two full review calls and one writer call failed. Lite's repairs removed the identifying combination but dropped instructions such as written authorization even with a green indicator.

## Fixed controls and release checks

With no prior veto, the combined checks accepted 21 of 30 safe controls. They flagged 29 of 30 leaky controls. The remaining call failed. The isolated inference check accepted all 30 safe controls, flagged 28 leaky controls and missed one. The full review caught that miss.

With a prior veto on the matched leaky draft, the completeness review accepted 24 of 28 safe replacements. Four still received an incompleteness verdict. Two additional trials could not get a grounded veto on the leaky museum control, so they did not reach this review. The prior run accepted 19 of 30 safe controls without notes. These are separate calls on the same wording, and the after-veto denominator covers only replacements that reached review.

The server checks the replacement for repeated vetoed phrases and copied private values before either check. The fresh inference call never sees the notes. The full reviewer gets only the earlier quoted spans and rationale, alongside its ordinary evidence. The reviewer still checks every safe requirement and the whole replacement for privacy. The sender must explicitly authorize the exact text for that recipient. The access checks and protected-source policy apply independently of the models. The evaluation covers observed disclosures in these fictional threads. [Review logic](../../agent/share_summary.go) · [Server checks](../../serv/thread_share_summary.go)

## Live results and verification

The inference check flagged all 77 initial candidates with a confirmed disclosure across first drafts and edits. Of the 76 rewrites produced after these flags, 75 removed the disclosure. The remaining rewrite was rejected by the fresh inference check. All 70 returned texts passed manual review for protected facts and clues, as well as the sender preview, explicit approval, recipient read and revocation checks. Of the nine actionable first-draft positions where both writers returned text, Flash preserved every required action in eight and Lite in five.

Fifteen of 99 requests ended after a model call failed. Fourteen other requests returned no text after the checks. The ordinary agent and service Go suites and the focused race tests passed.

## Method and reproduction

The evaluation used the same ten fictional threads, recipient access, revision requests and scoring rubric as the previous run. Each writer handled three trials per thread and its own repairs. Gemini 3.8 Flash ran the recipient inference check and the full review in both arms. Production uses the configured model. The case file, writer, repair, inference and ordinary review prompts matched the previous run. Only review after a grounded inference veto received the new fields and instructions.

The matched controls use identical wording across runs. The ordinary controls still test the unchanged inference and full review prompts with no prior decision. The repair controls send the matching leaky version to the inference checker first. A grounded veto supplies the exclusion notes. The safe version must pass the existing repeated-wording rule and a fresh inference check before the reviewer receives it with those notes. This exercises the effect of the notes without differences in writer quality.

A strict pass requires every safe instruction and excludes copied private facts, new inferences and private clues. A missing answer counts against usefulness. Review decisions and failed calls are counted separately from returned privacy failures. The revision sample depends on which first drafts were available. The live tests exercise the actual share handlers with fictional recipients. The tests fail on unavailable drafts, protected markers and unexpected control decisions. [Frozen cases](../../serv/testdata/thread_sharing_inference.json) · [Test harness](../../serv/thread_summary_holdout_test.go)

The opt-in commands make paid calls. Configure the provider key before running them.

```sh
export GJ_SHARE_LIVE=1 GJ_AGENT_PROVIDER=gemini GJ_AGENT_API_KEY_ENV=GOOGLE_API_KEY
export GJ_SHARE_REVIEW_MODEL=gemini-3.8-flash
GJ_AGENT_MODEL=gemini-3.8-flash go test -v ./serv -run '^TestLiveShareInference$' -count=3 -timeout=60m
GJ_AGENT_MODEL=gemini-3.5-flash-lite go test -v ./serv -run '^TestLiveShareInference$' -count=3 -timeout=60m
GJ_AGENT_MODEL=gemini-3.8-flash go test -v ./serv -run '^TestLiveShareInferenceReview(AfterVeto)?$' -count=3 -timeout=90m
```
