# DeepORG environments on Ax 25.6.13

The Go modules use `github.com/ax-llm/ax/packages/go@v0.0.0-20261216195456-9425165766ef`.
The Python client and all three extras use `axllm==25.6.13`.
The [training guide](../../training/README.md) includes the runnable example,
curriculum loop and final comparison procedure.

## Where each responsibility lives

| Previous implementation | Current owner | What stays in DeepORG |
|---|---|---|
| Per-worker mailboxes and parked requests in `cmd/eval_step.go` | `train.NewStepServer` and its supplied client | A request-scoped binding to the worker and selection stage |
| Open episode map, timers, completion dispatch, turn assembly and abandonment | `train.StepServer`, `ReapUntil`, `Shutdown` | Named task resolution, physical pool capacity and legacy wire fields |
| World setup and scoring interleaved in a single runner | `train.Environment` callbacks and the shared prepared episode runner | Frozen demo snapshots, roles, private queries, business rules and evidence |
| Training-only reward interpretation | `train.Verdict`, `Grade`, `Minimize`, `Maximize` | Published reward profiles, mutation checks and unscored infrastructure errors |
| Scalar cutoff and hand-built SFT rows | `sft_records` over Ax runs and turns | Recorded prompts, executor reply validation, authorship and split provenance |
| Hand-calculated confidence bounds | `pass_rate_interval` and `compare_checkpoints` | Frozen fixture validation, agreement between public and graded task IDs, resource totals and price inputs |

The existing TRL, verl and Tinker integrations already delegated sampling and
training to Ax. They still do. New paths use `Curriculum`, `TrainResult.report`,
the Tinker SDK loop and Go `AxAgent.Optimize` with GEPA. No additional
optimization loop or Python copy of a database is required.

## How a run reaches the verifier

Ax's `Prepare` callback resolves named tasks and reward profiles or a frozen
descriptor before admission. Host metadata carries the split and, for
scenarios, the fixture digest and maximum difficulty. Per-run metadata
carries the task ID, slug and split. Ax preserves prompt parts and its
opaque episode ID. DeepORG still translates flat resets and returns
the legacy named-task errors.

Ax admits one active request per world and queues up to the same number
of resets for at most two minutes. On shutdown the host cancels episodes,
drains HTTP handlers and joins step callbacks with `Shutdown`. If a deadline
expires, it waits again before closing pools or removing temporary files.

The worker runs through the same authenticated service handler in process.
An unbound request on a step world fails closed. Each prepared worker receives
Ax's client, run ID, turn recorder, stage identity and the normal usage hooks.
Only the executor and finalizer are trained. A configured support model
handles distillation and the responder. Selection stays on the policy.

Named tasks use `Runner.RunEpisode`, including write cleanup. Seeded attempts
lease a world in Setup and restore its snapshot once before verification
inputs are read. GenerateTask exposes only the instruction. The expected
result, collateral baseline, fixture fingerprint and mutation specification
remain private. Policy calls `RunPreparedEpisode` on the leased service.
Verify checks the saved evidence independently of the model's claims.
Teardown returns the lease even after cancellation. The next attempt always
resets before use, including after an interrupted write.

GEPA indexes training and validation examples at a fixed level. Only inputs
and descriptors enter the optimizer dataset. Ax checks private task
reproducibility and applies each candidate to a fresh program. Changed
instruction components transfer to the newly built permission-bound worker.
With `apply=false`, the artifact remains separate until explicitly loaded.
Only a separate loopback test server mounts the reserved test split.
Operators must keep the manifest and the test ports away from training jobs.

## Agent review

Ax runs the worker, validates tool arguments, carries structured results,
and emits usage and turn records. DeepORG still resolves the caller's
capabilities, binds database tools, tracks action evidence and enforces
permissions. Model-side answer checks, routing and escalation cannot grant
permissions or replace the independent verifier. The optional selection
stage uses Ax decisions for skill and catalog relevance. It keeps candidates
when a decision is refused. There is no required decision provider. Replacing
permission checks with relevance scores, or enabling another model for every
request, would change the task being measured. The service's existing
accounting and trace observers also serve requests outside training.

## What changed in revision 3

`episodeVerdict` supplies the explicit reward to `train.Grade`. An incorrect
attempt can earn 0.3 while failing a mandatory check. Every path uses the
same scalar, including GEPA. Python reads `run.score` and the all-checks
flag `passed`. The legacy domain verdict `pass` is available separately.
Only eligible training turns from verified runs can enter SFT. Simulator
and oracle failures abort scoring.

A loopback host can register a full GEPA artifact by name. Ax carries its
instruction changes through the Go context to `train.BindCandidate` on
a fresh worker with the caller's own permissions. The baseline and
candidate share the frozen test host. Training explicitly selects a
registered candidate with `with_optimization`. Ax's adaptive context
preserves the omission marker and recovery advice after a large tool result.

## Regression coverage

Run `go test -race ./agent/...` and
`GJ_TRAINING_PYTHON=$(command -v python3) go test -race ./cmd -run 'Test(Scenario|Step|Python|Pool|Wiring)'`
after installing the pinned client. Run `python3 -m unittest discover -s training/tests`
with the training extras. An explicitly configured wrong interpreter fails
the integration tests. The fixed account-count program should score 1.0,
the wrong output field should trigger an executor retry, and all nine
Python reply decisions should agree with Go. These fixtures test behavior.
They do not establish a model improvement.
