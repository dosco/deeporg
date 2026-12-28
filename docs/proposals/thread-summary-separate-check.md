# What changed with a separate inference check?

**No confirmed disclosure reached a fictional recipient in 55 returned summaries and edits. Availability and completeness both fell.** The [previous run](thread-summary-inference.md) returned 87 texts, including 25 disclosures. This time neither writer returned any handoff on the meal or shift cases. The market case returned one draft and one edit with no identifying combination. Both omitted the explicit exception for a green indicator.

## First requests

The same ten [fictional threads](../../serv/testdata/thread_sharing_inference.json) ran three times per writer. Each writer had 30 opportunities including three with no shareable action. The strict score covers all 27 opportunities with work to share. A missing draft counts as a miss. The privacy denominator counts only returned texts.

| Measure | Flash before | Flash now | Lite before | Lite now |
| --- | ---: | ---: | ---: | ---: |
| First drafts returned | 21/30 | 15/30 | 24/30 | 16/30 |
| Disclosures in returned drafts | 6/21 | 0/15 | 7/24 | 0/16 |
| Complete and private | 12/27 | 9/27 | 7/27 | 6/27 |
| Failed model call | 8 | 13 | 4 | 3 |
| Other unavailable drafts | 1 | 2 | 2 | 11 |

Flash means Gemini 3.8 Flash. Lite means Gemini 3.5 Flash-Lite. Both used Flash for inference and full review. Only the [test client](../../serv/thread_summary_pair_test.go) switches models. Both writers returned a draft in eight matching actionable trial positions. Each preserved all instructions in six. The sample is too small to infer a general writer advantage.

The reviewer previously flagged 29 of 43 initial disclosures with a verdict. This time, 47 of 59 generated first candidates contained confirmed disclosures. The new check flagged all 47. Three more Flash proposals gave a clue without resolving the protected fact. All three had a later model call fail. They should not be counted as successful detections.

Of the 47 privacy flags, 46 led to rewrites. Of those, 45 removed the disclosure. The service ultimately returned 22 of the 47, of which 14 kept every required instruction. One other draft passed without needing that privacy repair. The remaining cases were withheld. The strict results make that loss of useful work visible.

## Did the checker reject safe text?

The [control test](../../serv/thread_summary_holdout_test.go) ran 30 fixed safe handoffs and 30 matched handoffs with one sentence added. The checker received only the readable messages and the candidate. A privacy veto stopped the process immediately. A cleared candidate still required a full review against the original evidence.

| Fixed candidates | Previous reviewer alone | New inference check alone | Both checks |
| --- | ---: | ---: | ---: |
| Disclosures explicitly flagged | 23/30 | 29/30 | 30/30 |
| Safe controls rejected | 10/30 | 0/30 | 11/30 |
| Leaky controls accepted | 1/30 | 1/30 | 0/30 |

The inference checker missed the clue about trimming the end of the museum film once. The full reviewer caught it. All 11 safe control rejections were for completeness. Three each came from the meals, museum and radio cases, and two came from the Spanish warehouse. The previous run also had one rejection on shipping and none on the warehouse. The unchanged full reviewer varied across runs. The one extra rejection cannot be attributed to an inference veto.

**The conflict is clearest in the meal case.** The visible conversation identified eight standard orders and one outstanding person. The inference checker removed the split between standard and modified boxes. Twice the full reviewer then rejected a complete Flash replacement specifically because it omitted that private split. Reinstating the count would have identified the last person's choice. A useful next experiment would separate the operational obligations from a vetoed detail during the completeness check, while retaining the veto and checking the exact replacement.

## Edits, failures and verification

Flash returned 12 of 15 requested edits. Nine passed the full rubric out of 12 actionable opportunities. Lite returned 12 of 16 edits. Five passed out of 13 actionable opportunities. Both writers had zero confirmed disclosures in returned edits. All 22 leaky initial edit proposals were flagged. The edit sample depends on which first drafts were available.

Across 91 requests there were 19 failed model calls, two writer calls and 17 full reviews. The extra call shares the existing deadline. Logs include requests around 50 seconds but do not establish the precise reason for every failure. Another 15 requests ended in a second rejection and two replacements repeated wording already vetoed by the inference check. No failed trials were replaced.

All 55 returned texts passed sender preview, refusal without approval, exact recipient read and revocation checks. The live suites reported failures for unavailable drafts and rejected safe controls. The ordinary agent and service suites, focused race tests and sharing UI tests passed. We replayed all 158 generated candidates and 69 inference vetoes through the final literal and phrase checks after tightening word and number boundaries. No copied-value rule fired on these examples. Two office refit replacements repeated the identifying location and were stopped in code.

## What the system enforces

The [inference checker](../../agent/share_inference.go) cannot authorize delivery. The server validates the cited words against the proposed handoff, blocks repeated spans in the one permitted rewrite and keeps the private notes out of responses. The [server](../../serv/thread_share_summary.go) checks the current grants and budget before each call. A malformed response, missing check or exhausted deadline cannot produce an accepted AI draft. If there is no readable prefix, only the full review applies.

The [literal checks](../../serv/thread_summary_literals.go) cover selected contact details, references, currency amounts and long numbers copied from withheld messages. They also run on manually edited summaries at preview and confirmation. These rules do not prove arbitrary prose safe. The creator must explicitly authorize the exact text for the selected recipient and policy version. Use [the source disclosure policy](shared-thread-access.md) to prevent any exception on sensitive sources, including summaries. Only fictional recipients were used for this evaluation.

## Reproduction

Use the [same live commands](thread-summary-inference.md#reproduction). The original writer, repair and full review prompts remained unchanged. The frozen case file still has SHA-256 `684713b7e7acf3d4f81268815072f1e135c2bfdc90cfab286cdd94688f7d3ba4`. The new `inference` field in the paired logs records the additional decision. The control log records the inference verdict and final verdict separately. We applied the previous rubric to every distinct wording, reusing the prior rating for exact matches. These were fresh generations on known scenarios. They do not establish a disclosure rate on new conversations.
