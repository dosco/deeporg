package serv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// Write approvals. With agent.write_approval required, the data agent never
// runs an application-data or API write itself: it hands the final query to
// ProposeWrite, which dry-runs it inside a rolled-back transaction and stores
// it here as a pending approval. The user decides later, outside any agent
// run, through the gj_approval GraphQL root or POST /api/v1/agent/approvals/{id};
// only the exact stored query runs, as the user who asked for it.

const (
	approvalsRootTable  = "gj_approval"
	approvalStoreFields = `id thread_id run_id query variables_json namespace actions summary_json preview_json hash status result_json error account_id owner_id owner_role created_at expires_at decided_at continuation_pending origin watch_id event_id profile decided_by delegated_by run_as_id run_as_role expect_json outcome_status outcome_value outcome_due_at outcome_checked_at ` + approvalWaitFields

	approvalStatusPending  = "pending"
	approvalStatusApproved = "approved"
	approvalStatusRejected = "rejected"
	approvalStatusExpired  = "expired"
	approvalStatusExecuted = "executed"
	approvalStatusFailed   = "failed"

	approvalSettlementTimeout = 4 * time.Second
	approvalDefaultTTL        = 24 * time.Hour
	approvalPreviewRowsMax    = 20
)

var (
	errGoalPreparing    = errors.New("another request is preparing this goal. Check the original approval")
	errApprovalDecided  = errors.New("approval was already decided or changed")
	errApprovalNotFound = errors.New("approval not found")
	errApprovalStale    = errors.New("approval hash does not match: the proposal changed or the hash is wrong")
)

// dryRunDatabaseTypes are the engines whose transactions roll back every
// effect of a GraphJin mutation. Anything else (APIs, NanoDB, warehouses,
// managed translations) is held without a preview: a "dry run" against an
// API would really call it.
var dryRunDatabaseTypes = map[string]bool{
	"postgres": true, "mysql": true, "mariadb": true, "sqlite": true, "oracle": true, "mssql": true,
}

// resolvedWriteApproval is the effective agent.write_approval: the configured
// value, else required in agentic mode when the artifact store can hold
// proposals, else off.
func resolvedWriteApproval(conf *Config) string {
	if conf == nil {
		return gjagent.WriteApprovalOff
	}
	if v := strings.TrimSpace(conf.Agent.WriteApproval); v != "" {
		return v
	}
	if effectiveMode(conf) == "agentic" && conf.Core.Artifacts.Enabled {
		return gjagent.WriteApprovalRequired
	}
	return gjagent.WriteApprovalOff
}

func configApprovalsEnabled(conf *Config) bool {
	return conf != nil && conf.Core.Artifacts.Enabled &&
		resolvedWriteApproval(conf) == gjagent.WriteApprovalRequired
}

func (s *graphjinService) approvalsEnabled() bool {
	return s != nil && configApprovalsEnabled(s.conf())
}

func (s *graphjinService) approvalTTL() time.Duration {
	if s == nil || s.conf() == nil {
		return approvalDefaultTTL
	}
	if d, err := time.ParseDuration(strings.TrimSpace(s.conf().Agent.WriteApprovalTTL)); err == nil && d > 0 {
		return d
	}
	return approvalDefaultTTL
}

// --- run thread ---------------------------------------------------------------

type runThreadKey struct{}

type runThreadRef struct{ threadID, runID, bot string }

// withRunThread records the thread and run a turn belongs to, so a write it
// holds is filed against them and its outcome is reported there.
func withRunThread(ctx context.Context, threadID, runID string) context.Context {
	return withRunSpeaker(ctx, threadID, runID, "")
}

func withRunSpeaker(ctx context.Context, threadID, runID, bot string) context.Context {
	return context.WithValue(ctx, runThreadKey{}, runThreadRef{threadID: threadID, runID: runID, bot: bot})
}

func runThreadFrom(ctx context.Context) runThreadRef {
	ref, _ := ctx.Value(runThreadKey{}).(runThreadRef)
	return ref
}

// Approval origins: who started the run that proposed a write.
const (
	approvalOriginChat         = "chat"
	approvalOriginRoutine      = "routine"
	approvalOriginContinuation = "continuation"
)

type runOriginKey struct{}

// Set only by the lead on an explicit, measured proposal.
type verifiedProposalKey struct{}

// runOrigin says what started a run, so a write it holds can be traced back
// to it and, after the decision, continued in its context.
type runOrigin struct {
	Origin  string
	WatchID string
	EventID string
	Profile string
	// DelegatedBy is the person a service-identity run acts for; RunAsID and
	// RunAsRole are the identity it runs as.
	DelegatedBy string
	RunAsID     string
	RunAsRole   string
	WatchLease  string
}

func withRunOrigin(ctx context.Context, origin runOrigin) context.Context {
	return context.WithValue(ctx, runOriginKey{}, origin)
}

func runOriginFrom(ctx context.Context) runOrigin {
	origin, _ := ctx.Value(runOriginKey{}).(runOrigin)
	if origin.Origin == "" {
		origin.Origin = approvalOriginChat
	}
	return origin
}

// --- proposing ----------------------------------------------------------------

// approvalHash pins a proposal to its exact query and to the person who asked
// for it, so a hash cannot be reused for another write or another caller.
func approvalHash(query, variablesJSON, namespace, ownerID, ownerRole string, digest ...string) string {
	parts := []string{query, variablesJSON, namespace, ownerID, ownerRole}
	if len(digest) > 0 && digest[0] != "" {
		parts = append(parts, digest[0])
	}
	raw, _ := json.Marshal(parts)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func storedApprovalHash(row map[string]any) string {
	digest := reviewedEffectDigest(approvalDigest(row), storedApprovalWatchLease(row))
	return approvalHash(stringMapValue(row, "query"), stringMapValue(row, "variables_json"), stringMapValue(row, "namespace"),
		stringMapValue(row, "owner_id"), stringMapValue(row, "owner_role"), metricDecisionDigest(digest, approvalExpectationText(row)))
}

// ProposeWrite dry-runs a held write and stores it as a pending approval. The
// dry run goes through ExecuteGraphQL, so a write that would fail returns the
// same failure the real write would have, and nothing is stored.
func (r *serviceAgentRuntime) ProposeWrite(ctx context.Context, args map[string]any) (any, *gjagent.Approval, error) {
	if ctx.Value(accessHistoryWorkerKey{}) != nil {
		return nil, nil, errAccessResourceUnavailable
	}
	type proposal struct {
		Result   any
		Approval *gjagent.Approval
	}
	p, err := gjagent.Checkpoint(ctx, "propose", args, true, func() (proposal, error) {
		result, approval, err := r.proposeWrite(gjagent.WithStepJournal(ctx, nil), args)
		return proposal{result, approval}, err
	})
	return p.Result, p.Approval, err
}

func (r *serviceAgentRuntime) proposeWrite(ctx context.Context, args map[string]any) (any, *gjagent.Approval, error) {
	return r.proposeBoundWrite(ctx, args, "", nil)
}

// Document and delegated policy paths can supply a durable request identity.
// No model-controlled argument can choose the origin or override a policy.
func (r *serviceAgentRuntime) proposeBoundWrite(ctx context.Context, args map[string]any, id string, doc *documentActionRef) (any, *gjagent.Approval, error) {
	return r.prepareBoundProposal(ctx, args, id, doc, nil)
}

// A recovery draft stops before any insert or autonomy decision. Its pending
// approval and the parent's terminal observation must commit together.
func (r *serviceAgentRuntime) prepareBoundProposal(ctx context.Context, args map[string]any, id string, doc *documentActionRef, draft *recoveryDraft) (any, *gjagent.Approval, error) {
	s := r.service
	query := strings.TrimSpace(stringArg(args, "query"))
	actions := gjagent.MutationActionsWith(query, s.apiRootActions())
	verified, _ := ctx.Value(verifiedProposalKey{}).(bool)
	requester := ctx
	goal, _ := args["propose_goal"].(bool)
	if only, _ := ctx.Value(goalProposalOnlyKey{}).(bool); only && !goal {
		return nil, nil, errors.New("this delegation holds goal plans only. Supply the records and their final values using goal and propose_goal")
	}
	if goal {
		if r.conf.ReadOnly || !s.approvalsEnabled() || doc != nil && !strings.HasPrefix(id, documentApprovalPrefix) || gjagent.ContainsMutationOperation(query) {
			return nil, nil, errors.New("a goal proposal requires a goal query, write access and owner approval")
		}
		if _, err := core.GoalTargets(query); err != nil {
			return nil, nil, err
		}
		ctx = withAgentCaller(ctx)
		actions = []string{gjagent.CapabilityActionDataUpdate}
	}
	if verified && !goal {
		dataChange := len(actions) == 1 && (actions[0] == gjagent.CapabilityActionDataUpdate ||
			actions[0] == gjagent.CapabilityActionDataInsert || actions[0] == gjagent.CapabilityActionDataDelete)
		if doc != nil || !dataChange || len(gjagent.MutationRootFields(query)) != 1 {
			return nil, nil, errors.New("this proposal requires one data change")
		}
	}
	origin := runOriginFrom(ctx)
	ownerID, signedIn := artifactUserID(ctx)
	if origin.DelegatedBy != "" {
		// The accountable owner decides a service identity's proposal.
		ownerID = origin.DelegatedBy
	}
	accountID := workAccountID(ctx)
	lease, err := s.proposalWatchLease(ctx, origin, ownerID, accountID)
	if err != nil {
		return nil, nil, err
	}
	if lease != nil {
		if (goal && !lease.policyGoal() && (lease.Blueprint == nil || lease.Blueprint.Review != "")) || (!goal && lease.policyGoal()) || len(actions) != 1 || actions[0] != gjagent.CapabilityActionDataUpdate || !goal && len(gjagent.MutationRootFields(query)) != 1 {
			return nil, nil, errors.New("a time-limited routine can request approval for an update to one record")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, lease.Expires)
		defer cancel()
	}
	// A configuration change is validated and held for an admin to approve,
	// never dry-run as a data write (agent_config_guard.go).
	if gjagent.ContainsMutationOperation(query) {
		if touches, _ := configChangeActions(actions); touches {
			if gjagent.HasMetricExpectation(args["expect"]) {
				return nil, nil, errMetricChange
			}
			if !s.mayProposeConfigChange(ctx) {
				// Run as the caller: to anyone but an admin, gj_config
				// answers like a root that does not exist.
				out, err := r.ExecuteGraphQL(ctx, args)
				return out, nil, err
			}
			return s.proposeConfigChange(ctx, query, args["variables"], stringArg(args, "namespace"))
		}
	}
	if doc == nil && !s.approvalsEnabled() {
		return nil, nil, fmt.Errorf("this write did NOT execute: write approvals need the artifact store")
	}
	if !signedIn {
		return nil, nil, fmt.Errorf("this write did NOT execute: a write that needs approval needs a signed-in user to approve it")
	}
	varsJSON := "{}"
	if v, ok := args["variables"]; ok && v != nil {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, nil, err
		}
		varsJSON = string(raw)
	}
	namespace := stringArg(args, "namespace")

	// A change to existing watches is never dry-run: gj_watch lives in
	// GraphJin's own store, whose writes do not join the preview transaction.
	// Its preview lists the watches it targets instead (previewWatchChange).
	watchChange := gjagent.WatchChangeWrite(query)
	var database, table, reason string
	var compileErrors []string
	var plan core.GoalPlan
	if goal {
		if err := s.goalPermitted(ctx); err != nil {
			return nil, nil, err
		}
		var err error
		plan, err = s.gj().PlanGoal(ctx, query, json.RawMessage(varsJSON), goalRequestConfig(namespace))
		if err != nil {
			return nil, nil, err
		}
		if len(plan.Steps) == 0 {
			return map[string]any{"data": map[string]any{"goal": plan}}, nil, nil
		}
		if lease != nil && !lease.allowsGoal(plan.Steps, true) {
			return nil, nil, errBlueprintRoute
		}
		origin := runOriginFrom(ctx).Origin
		// An interactive proposal holds Core's freshly computed plan and
		// verifies it again on approval. Unattended runs also need evidence
		// from their investigation to justify proposing the change.
		if origin == approvalOriginRoutine || origin == approvalOriginContinuation {
			if !s.goalEvidenceCurrent(ctx, namespace, plan, proofFrom(ctx)) {
				return nil, nil, gjagent.ErrProposalEvidence
			}
		}
		database, table = plan.Steps[0].Source, plan.Steps[0].Table
	} else if watchChange {
		table = "gj_watch"
	} else {
		database, table, reason, compileErrors = s.approvalDryRunTarget(ctx, query, varsJSON, namespace)
	}
	if doc != nil && (len(compileErrors) != 0 || reason != "" || database != s.gj().DefaultDatabase() || len(actions) != 1 || actions[0] != gjagent.CapabilityActionDataInsert && actions[0] != gjagent.CapabilityActionDataUpdate) {
		return nil, nil, errDocumentAccess
	}
	if len(compileErrors) != 0 {
		// The write cannot compile, so it would fail: report it as the failed
		// execution it is. Never run it to find out.
		errs := make([]any, 0, len(compileErrors))
		for _, message := range compileErrors {
			errs = append(errs, map[string]any{"message": message})
		}
		return map[string]any{"errors": errs}, nil, nil
	}
	// A change proposed with nobody watching must say what it should achieve:
	// that is how its owner, and the ledger, learn whether it worked.
	expectation, expectJSON, measure, err := s.prepareChangeExpectation(ctx, namespace, args["expect"], goal)
	if err != nil && gjagent.HasMetricExpectation(args["expect"]) {
		return nil, nil, fmt.Errorf("no change was proposed. Keep the requested metric target: %w", err)
	}
	metricCheck := expectation != nil && expectation.Metric != nil
	if metricCheck && (doc != nil || lease != nil || origin.RunAsID != "" || origin.DelegatedBy != "" || !goal && (!changesExistingRows(actions) || len(actions) != 1 || len(gjagent.MutationRootFields(query)) != 1 || reason != "" || watchChange)) {
		return nil, nil, errMetricChange
	}
	// Reviewed goals verify the requested row state in Core. An unattended
	// run still needs an explicit outcome and follow-up window below.
	if verified && !goal && err == nil && expectation == nil {
		return nil, nil, fmt.Errorf("this proposal needs a measurable outcome. Pass expect, for example expect: %s", expectationExample(table))
	}
	if origin := runOriginFrom(ctx); err == nil && expectation == nil && (origin.Origin == approvalOriginRoutine || origin.Origin == approvalOriginContinuation) {
		return nil, nil, fmt.Errorf("this write did NOT execute: a change proposed with nobody watching must say what it should achieve. "+
			"Execute the same mutation again with expect, for example expect: %s", expectationExample(table))
	}
	if err != nil {
		// Name the whole shape, not only the field that failed first. Told
		// one field at a time, a model that guessed the shape (expect:
		// {table, operation, where}) spent a step on value, another on
		// within_hours, then query, then path, and ran out before the change
		// was ever proposed.
		return nil, nil, fmt.Errorf("this write did NOT execute: %w. Execute the same mutation again with expect in this shape, for example expect: %s", err, expectationExample(table))
	}
	out := any(map[string]any{"data": map[string]any{}})
	preview := map[string]any{"available": false, "reason": reason}
	var target *approvalTargets
	var impact *core.OutcomeReport
	if !goal && !watchChange && changesExistingRows(actions) {
		if reason != "" {
			return nil, nil, errTargetUnavailable
		}
		target, err = s.approvalTargets(ctx, database, table, query, varsJSON, namespace)
		if err != nil {
			return nil, nil, err
		}
	}
	if metricCheck && !goal {
		if target == nil {
			return nil, nil, errMetricChange
		}
		if expectation.Metric.Scenario != nil {
			only, err := r.prepareScenarios(ctx, target, query, expectation, measure)
			if err != nil || only != nil {
				return only, nil, err
			}
		} else {
			impact = &core.OutcomeReport{}
			target.review = target.review.WithOutcome(measure, impact)
		}
	}
	if goal {
		preview = goalPreview(plan)
	} else if watchChange {
		listed, failed := r.previewWatchChange(ctx, args)
		if failed != nil {
			return failed, nil, nil
		}
		preview = listed
	} else if reason == "" {
		dryRun, rows, changed, err := r.dryRunWrite(ctx, database, args, target)
		if err != nil {
			return nil, nil, err
		}
		if dryRunFailed(dryRun) {
			return dryRun, nil, nil
		}
		out = dryRun
		// rows is how many rows the write changes: the engine's own count when
		// it keeps one, else the rows the write returned, which can undercount.
		preview = map[string]any{"available": true, "rows": len(rows), "counted": changed >= 0, "sample": capRows(rows, approvalPreviewRowsMax)}
		if changed >= 0 {
			preview["rows"] = changed
		}
	}

	if doc != nil && (!core.SourceAccessStillCurrent(ctx) || !goal && (len(resultRows(out)) != 1 || intFromAny(preview["rows"]) != 1)) {
		return nil, nil, errDocumentAccess
	}
	summary := approvalSummary(actions, table, preview)
	role := runtimeRoleClass(ctx)
	var digest string
	if target != nil {
		digest = target.digest
	}
	if goal {
		digest = plan.Fingerprint
		summary = goalSummary(plan)
	}
	if metricCheck {
		if p := expectation.Metric.Scenario; p != nil {
			impact, err = p.impact()
			if err != nil {
				return nil, nil, err
			}
			preview["kind"] = "scenario"
			summary += " using scenario " + p.Request.Select
			if monitor := p.Request.Monitor; monitor != nil {
				summary += monitor.description(expectation.WithinHours)
			}
			if draft != nil {
				if err := draft.bind(p); err != nil {
					return nil, nil, err
				}
				summary = "Recovery for " + draft.parent + ". " + summary
			}
		}
		view, message, err := expectation.metricPreview(impact)
		if err != nil {
			return nil, nil, err
		}
		if impact != nil && !impact.Check.Met {
			return map[string]any{"impact": view, "errors": []any{map[string]any{"message": "The preview missed the required target. No write or approval was created."}}}, nil, nil
		}
		preview["impact"] = view
		summary += ". " + message
		expectJSON = mustMarshalString(expectation)
	}
	if lease != nil && !goal && (target == nil || digest == "" || intFromAny(preview["rows"]) != 1) {
		return nil, nil, errors.New("a time-limited routine can request approval for an update to one record")
	}
	// Only an explicit policy can request automatic execution. Keep the
	// normal Inbox path if Core cannot count the change or the rule changed.
	var policyDecision gjagent.AutonomyDecision
	if lease != nil && lease.Count != nil && lease.Count.AutoRule != "" {
		policyDecision = gjagent.ResolveAutonomy(s.conf().Agent.Autonomy, actions, table, 1)
		if preview["counted"] != true || policyDecision.Level == gjagent.AutonomyAsk || policyDecision.Rule != lease.Count.AutoRule {
			lease.Count.AutoRule = ""
		}
	}
	hash := approvalHash(query, varsJSON, namespace, ownerID, role, metricDecisionDigest(reviewedEffectDigest(digest, lease), expectJSON))
	ref := runThreadFrom(ctx)
	now := time.Now().UTC()
	expires := now.Add(s.approvalTTL())
	actionsJSON, _ := json.Marshal(actions)
	details := map[string]any{"text": summary, "table": table, "database": database, "actions": actions}
	if expectation != nil {
		// An old observation belongs to the data scope that proposed it.
		details["outcome_scope"] = proposalScope(ctx, database, table, namespace)
	}
	if metricCheck {
		details["metric_expectation"], expectJSON = expectJSON, metricExpectationRef
	}
	if m, ok := ctx.Value(workspaceContextKey{}).(workspaceMembership); ok && s.conf().AccessUsageDays > 0 {
		details["usage_actor"] = usageActor(ctx, m, "")
	}
	if lease != nil {
		details["watch_lease"] = lease
		if c := lease.Count; c != nil {
			summary = fmt.Sprintf("Only while the Blueprint count is %s %d, %s", c.Direction, c.Threshold, summary)
			details["text"] = summary
		}
		if lease.Blueprint != nil {
			details["task"] = lease.Blueprint.Task
			if !goal {
				summary = "Hold queued south dispatch " + lease.Blueprint.Subject + " only while payment is cleared and more than one dispatch is queued."
				details["text"] = summary
			} else if handoff := lease.Blueprint.Handoff; handoff != nil {
				summary = "Requires a current team clearance and verified link to dispatch " + handoff.Dispatch + ". " + summary
				details["text"] = summary
			}
		}
		if lease.Expires.Before(expires) {
			expires = lease.Expires
		}
	}
	if goal {
		if taskID, _ := ctx.Value(goalTaskKey{}).(string); taskID != "" {
			pin, err := s.currentGoalTask(ctx, ownerID, accountID, taskID)
			if err != nil {
				return nil, nil, err
			}
			details["task"] = goalTaskBinding{ID: taskID, Pin: pin}
		}
	}
	if digest != "" {
		details["target_digest"] = digest
	}
	if lease != nil && lease.Permission != "" {
		if id != lease.EventID || !(strings.HasPrefix(id, permissionApprovalPrefix) || goal && (lease.Blueprint != nil || lease.policyGoal()) && strings.HasPrefix(id, goalApprovalPrefix)) {
			return nil, nil, errPermissionEnded
		}
	} else if doc != nil {
		details["document"] = doc
	} else if goal {
		id = goalApprovalPrefix + taskRandomHex()
	} else {
		id = "apr_" + taskRandomHex()
	}
	summaryJSON, _ := json.Marshal(details)
	previewJSON, _ := json.Marshal(preview)
	input := map[string]any{
		"id": id, "thread_id": ref.threadID, "run_id": ref.runID,
		"query": query, "variables_json": varsJSON, "namespace": namespace, "actions": string(actionsJSON),
		"summary_json": string(summaryJSON), "preview_json": string(previewJSON), "hash": hash,
		"status": approvalStatusPending, "result_json": "", "error": "",
		"account_id": accountID, "owner_id": ownerID, "owner_role": role,
		"created_at": now.Format(time.RFC3339Nano), "expires_at": expires.Format(time.RFC3339Nano), "decided_at": "",
	}
	for k, v := range map[string]string{
		"origin": origin.Origin, "watch_id": origin.WatchID, "event_id": origin.EventID, "profile": origin.Profile,
		"decided_by": "", "delegated_by": origin.DelegatedBy, "run_as_id": origin.RunAsID, "run_as_role": origin.RunAsRole,
		"expect_json": expectJSON, "outcome_status": "", "outcome_value": "", "outcome_due_at": "", "outcome_checked_at": "",
	} {
		input[k] = v
	}
	if metricCheck && expectation.Metric.Scenario != nil {
		if !s.canReceiptApproval(withAgentCaller(ctx), input) {
			return nil, nil, errScenarioReceipt
		}
		preview["selection"] = expectation.Metric.Scenario.Request.Select
	}
	approval := &gjagent.Approval{
		ID: stringFromAny(input["id"]), Hash: hash, Summary: summary,
		Query: query, Variables: parseJSONValue(varsJSON), Preview: preview,
		ExpiresAt: expires.Format(time.RFC3339),
	}
	if expectation != nil {
		approval.Expect = expectation.describe()
	}

	if draft != nil {
		if !metricCheck || expectation.Metric.Scenario == nil || expectation.Metric.Scenario.RecoveryOf != draft.parent || doc != nil || goal || lease != nil || !core.SourceAccessStillCurrent(ctx) || s.approvalStillPermitted(withAgentCaller(ctx), input) != nil {
			return nil, nil, errScenarioUnavailable
		}
		draft.input = input
		return out, approval, nil
	}

	// A configured autonomy rule may run the write now instead of holding it.
	decision := gjagent.AutonomyDecision{Level: gjagent.AutonomyAsk}
	// Autonomy needs the engine's own count of changed rows: max_rows must not
	// rest on a count that can be low.
	if !metricCheck && lease == nil && !goal && !verified && preview["available"] == true && preview["counted"] == true && len(gjagent.MutationRootFields(query)) == 1 {
		decision = gjagent.ResolveAutonomy(s.conf().Agent.Autonomy, actions, table, intFromAny(preview["rows"]))
	}
	if doc != nil {
		if err := s.approvalStillPermitted(ctx, input); err != nil {
			return nil, nil, err
		}
		if err := s.checkDocumentApproval(ctx, input); err != nil {
			return nil, nil, err
		}
		if !s.approvalsEnabled() {
			if resolvedWriteApproval(s.conf()) != gjagent.WriteApprovalOff {
				return nil, nil, errDocumentAccess
			}
			decision = gjagent.AutonomyDecision{Level: gjagent.AutonomyAuto, Rule: "explicit submission"}
		}
		if decision.Level != gjagent.AutonomyAsk {
			// Reserve the identity before any direct execution. An interrupted claim
			// remains visible and can never be replayed as a second write.
			input["status"] = approvalStatusApproved
			input["decided_by"] = decision.Rule
			input["decided_at"] = storeNow()
			if err := s.insertApproval(ctx, input); err != nil {
				return nil, nil, err
			}
			return r.runAutonomousWrite(withAgentCaller(ctx), input, approval, decision)
		}
	}
	if decision.Level != gjagent.AutonomyAsk {
		if err := s.approvalStillPermitted(ctx, input); err == nil {
			return r.runAutonomousWrite(ctx, input, approval, decision)
		}
	}

	if lease != nil && (lease.Blueprint != nil || lease.Count != nil) {
		auto := lease.Count != nil && lease.Count.AutoRule != ""
		if auto {
			// Reserve the decision with the permission and case before the
			// effect. A lost result can never authorize a second dispatch.
			input["status"], input["decided_by"], input["decided_at"] = approvalStatusApproved, policyDecision.Rule, storeNow()
		}
		// Core plans as the agent. Reserve a count proposal as the original
		// monitor owner so the transaction can re-read the private assignment.
		reserve := ctx
		if lease.policyGoal() {
			var cancel context.CancelFunc
			reserve, cancel = context.WithDeadline(requester, lease.Expires)
			defer cancel()
		}
		if err := s.storeBlueprintApproval(reserve, input, lease); err != nil {
			return nil, nil, err
		}
		if auto {
			exec := context.WithValue(withAgentCaller(ctx), countApprovalOwner{}, ctx)
			return r.runAutonomousWrite(exec, input, approval, policyDecision)
		}
		s.notify(ctx, approvalPendingNotification(input, summary))
		return out, approval, nil
	}
	if lease != nil && lease.Permission != "" {
		if err := s.approvalStillPermitted(ctx, input); err != nil {
			return nil, nil, err
		}
	}
	if err := s.insertApproval(ctx, input); err != nil {
		return nil, nil, fmt.Errorf("this write did NOT execute: storing it for approval failed: %w", err)
	}
	s.notify(ctx, approvalPendingNotification(input, summary))
	return out, approval, nil
}

// previewWatchChange lists the watches a held watch change targets, as the
// caller, by the change's own where clause. Listing them only reads. A where
// clause the listing refuses would fail the change too, so that failure is
// returned instead of a preview, and nothing is held.
func (r *serviceAgentRuntime) previewWatchChange(ctx context.Context, args map[string]any) (map[string]any, any) {
	listQuery, ok := gjagent.WatchChangeTargetQuery(stringArg(args, "query"))
	if !ok {
		return map[string]any{"available": false, "reason": "the watches it changes could not be listed"}, nil
	}
	listed, err := r.ExecuteGraphQL(ctx, map[string]any{"query": listQuery, "variables": args["variables"], "namespace": args["namespace"]})
	if err != nil {
		return map[string]any{"available": false, "reason": "the watches it changes could not be listed"}, nil
	}
	if dryRunFailed(listed) {
		return nil, listed
	}
	rows := resultRows(listed)
	// A listing can stop at a page limit, so it is no count autonomy may use.
	return map[string]any{"available": true, "rows": len(rows), "counted": false, "sample": capRows(rows, approvalPreviewRowsMax)}, nil
}

// runAutonomousWrite runs a write an autonomy rule allows, as the run's own
// identity, and records it as an approval decided by that rule, so every
// change the agent made on its own is on the record. With notify, the owner
// is told.
func (r *serviceAgentRuntime) runAutonomousWrite(ctx context.Context, input map[string]any, approval *gjagent.Approval, decision gjagent.AutonomyDecision) (any, *gjagent.Approval, error) {
	s := r.service
	res, runErr := s.executeApprovalData(ctx, input)
	status, resultJSON, errText := approvalStatusExecuted, "", ""
	out := map[string]any{"data": map[string]any{}}
	if res != nil {
		raw, _ := json.Marshal(res)
		resultJSON = string(raw)
		if len(res.Data) != 0 {
			out["data"] = parseJSONValue(string(res.Data))
		}
	}
	if runErr != nil {
		status, errText = approvalStatusFailed, runErr.Error()
	} else if res != nil && len(res.Errors) != 0 {
		status, errText = approvalStatusFailed, res.Errors[0].Message
	} else if strings.HasPrefix(approval.ID, documentApprovalPrefix) && len(resultRows(res)) != 1 {
		status, errText = approvalStatusFailed, "The form change could not be confirmed. Check the record before submitting again."
	}
	if errText != "" {
		out["errors"] = []any{map[string]any{"message": errText}}
	}
	input["status"] = status
	input["result_json"] = resultJSON
	input["error"] = truncateUTF8(errText, 4096)
	input["decided_by"] = decision.Rule
	input["decided_at"] = storeNow()
	if status == approvalStatusExecuted {
		for k, v := range outcomeSchedule(input, time.Now()) {
			input[k] = v
		}
	}
	if strings.HasPrefix(approval.ID, documentApprovalPrefix) || strings.HasPrefix(approval.ID, permissionApprovalPrefix) {
		if _, err := s.transitionApproval(ctx, input, approvalChange{from: approvalStatusApproved, status: status, result: resultJSON, message: errText}); err != nil {
			return nil, nil, err
		}
	} else if err := s.insertApproval(ctx, input); err != nil && s.log != nil {
		// The write ran; losing its record must not report it as not run.
		s.log.Warnf("autonomous write %s ran but its record failed: %v", input["id"], err)
	}
	approval.Status, approval.DecidedBy = status, decision.Rule
	if decision.Level == gjagent.AutonomyNotify && status == approvalStatusExecuted {
		s.notify(ctx, notification{
			OwnerID: stringFromAny(input["owner_id"]), AccountID: stringFromAny(input["account_id"]), DelegatedBy: stringFromAny(input["delegated_by"]),
			Kind: notificationAutonomousWrite, Severity: notificationSeverityInfo,
			Title: "The agent made a change on its own", Body: approval.Summary + " (allowed by " + decision.Rule + ")",
			RefKind: "approval", RefID: approval.ID, Link: approvalLink(stringFromAny(input["thread_id"])),
			DedupeKey: "autonomy:" + approval.ID,
		})
	}
	return out, approval, nil
}

// approvalPendingNotification asks the owner to decide a held write. Deciding
// it settles the notification (approvalPendingKey).
func approvalPendingNotification(row map[string]any, summary string) notification {
	id := stringFromAny(row["id"])
	return notification{
		OwnerID: stringFromAny(row["owner_id"]), AccountID: stringFromAny(row["account_id"]),
		Kind: notificationApprovalPending, Severity: notificationSeverityAction,
		Title: "A change is waiting for your approval", Body: summary,
		RefKind: "approval", RefID: id, Link: approvalLink(stringFromAny(row["thread_id"])),
		DedupeKey: approvalPendingKey(id),
	}
}

func approvalPendingKey(approvalID string) string { return "approval:" + approvalID + ":pending" }

func approvalLink(threadID string) string {
	if threadID != "" {
		return "/user/agent?thread=" + threadID
	}
	return "/user/inbox"
}

// approvalDryRunTarget names the database a write would change and its root
// table, or why it cannot be dry-run, or the errors that stop it compiling.
// It compiles the query without running it.
func (s *graphjinService) approvalDryRunTarget(ctx context.Context, query, varsJSON, namespace string) (database, table, reason string, compileErrors []string) {
	if s.gj() == nil {
		return "", "", "the engine is not ready", nil
	}
	document, err := core.ParseDocument(query)
	if err != nil {
		return "", "", "", []string{err.Error()}
	}
	rc := &core.RequestConfig{}
	if namespace != "" {
		rc.SetNamespace(namespace)
	}
	plan, err := s.gj().ExplainDocument(ctx, document, json.RawMessage(varsJSON), rc)
	if err != nil {
		return "", "", "", []string{err.Error()}
	}
	if len(plan.Roots) == 0 {
		return "", "", "the write could not be compiled for a preview", nil
	}
	root := plan.Roots[0]
	table, database = root.Table, root.Source
	if plan.CrossSource {
		return database, table, "the write spans more than one database", nil
	}
	if plan.Remote {
		return database, table, "this source cannot be dry-run without side effects", nil
	}
	kind, ok := s.dryRunDatabaseKind(database)
	if !ok || !dryRunDatabaseTypes[kind] || s.dbs()[database] == nil {
		return database, table, "this source cannot be dry-run without side effects", nil
	}
	return database, table, "", nil
}

// dryRunDatabaseKind is a configured database's engine, or false for a
// managed or unknown one.
func (s *graphjinService) dryRunDatabaseKind(database string) (string, bool) {
	dbConf, ok := s.conf().Core.Resolved.Databases[database]
	if !ok && len(s.conf().Core.Resolved.Databases) == 0 {
		dbConf = core.DatabaseConfig{Type: s.conf().Core.Resolved.DBType}
		ok = true
	}
	if !ok || dbConf.ManagedType != "" {
		return "", false
	}
	return strings.ToLower(strings.TrimSpace(dbConf.Type)), true
}

// dryRunWrite runs the write inside a transaction it always rolls back, and
// returns the result with the rows the write returned.
func (r *serviceAgentRuntime) dryRunWrite(ctx context.Context, database string, args map[string]any, target *approvalTargets) (any, []any, int64, error) {
	db := r.service.dbs()[database]
	if db == nil {
		return nil, nil, -1, fmt.Errorf("this write did NOT execute: its database %q is not connected", database)
	}
	tx, err := db.BeginTx(ctx, target.txOptions())
	if err != nil {
		return nil, nil, -1, fmt.Errorf("this write did NOT execute: its preview could not start: %w", err)
	}
	query := stringArg(args, "query")
	// Count an update or delete by its own filter before the preview writes.
	// Its returned rows can undercount. Inserts count their returned rows.
	changed := int64(-1)
	var out any
	dryCtx := withAccessTx(gjagent.WithDryRun(context.WithValue(ctx, auditDryRunKey{}, true), tx), db, tx)
	run := func(ctx context.Context) error {
		var err error
		out, err = r.ExecuteGraphQL(ctx, args)
		if lease, ok := ctx.Value(permissionProposalKey{}).(approvalWatchLease); ok && lease.Permission != "" && err == nil && target != nil && !dryRunFailed(out) {
			out, err = target.confirmPermissionChange(ctx, r.service.gj(), tx)
		}
		return err
	}
	if target == nil {
		err = core.RollbackCacheTransaction(dryCtx, tx, run)
	} else {
		target.digest, err = r.service.gj().PreviewRowsTx(dryCtx, tx, target.review, func(ctx context.Context, rows []map[string]any) error {
			if proof := proofFrom(ctx); proof != nil {
				if len(rows) == 0 {
					return gjagent.ErrProposalEvidence
				}
				for _, row := range rows {
					if !proof.supports(target, row) {
						return gjagent.ErrProposalEvidence
					}
				}
			}
			changed = int64(len(rows))
			return run(ctx)
		})
		if err != nil && changed < 0 && !errors.Is(err, core.ErrOutcomeUnmet) && !errors.Is(err, gjagent.ErrProposalEvidence) {
			err = errTargetUnavailable
		}
	}
	if err != nil {
		return out, nil, -1, err
	}
	rows := resultRows(out)
	if insertOnly(query) {
		changed = int64(len(rows))
	}
	return out, rows, changed, nil
}

func insertOnly(query string) bool {
	actions := gjagent.MutationActions(query)
	if len(actions) == 0 {
		return false
	}
	for _, action := range actions {
		if action != gjagent.CapabilityActionDataInsert {
			return false
		}
	}
	return true
}

// dryRunFailed reports a dry run that returned errors and no data.
func dryRunFailed(out any) bool {
	value := resultMap(out)
	errs, _ := value["errors"].([]any)
	return len(errs) != 0 && len(resultRows(out)) == 0
}

func resultMap(out any) map[string]any {
	raw, err := json.Marshal(out)
	if err != nil {
		return nil
	}
	var value map[string]any
	_ = json.Unmarshal(raw, &value)
	return value
}

// resultRows flattens a mutation result's root selections into rows.
func resultRows(out any) []any {
	data, _ := resultMap(out)["data"].(map[string]any)
	var rows []any
	for _, value := range data {
		switch v := value.(type) {
		case []any:
			rows = append(rows, v...)
		case map[string]any:
			rows = append(rows, v)
		}
	}
	return rows
}

func capRows(rows []any, max int) []any {
	if len(rows) > max {
		return rows[:max]
	}
	return rows
}

// approvalSummary is the one line a person reads before deciding.
func approvalSummary(actions []string, table string, preview map[string]any) string {
	verb := "change"
	if len(actions) == 1 {
		switch actions[0] {
		case gjagent.CapabilityActionDataInsert:
			verb = "insert"
		case gjagent.CapabilityActionDataUpdate:
			verb = "update"
		case gjagent.CapabilityActionDataDelete:
			verb = "delete"
		case gjagent.CapabilityActionAPIWrite, gjagent.CapabilityActionAPIDelete:
			verb = "call"
		}
	}
	if strings.EqualFold(table, "gj_watch") {
		return watchChangeSummary(actions, preview)
	}
	if table == "" {
		table = "the data"
	}
	if available, _ := preview["available"].(bool); !available {
		return fmt.Sprintf("%s %s (not previewed: %s)", verb, table, stringFromAny(preview["reason"]))
	}
	n := intFromAny(preview["rows"])
	noun := "rows"
	if n == 1 {
		noun = "row"
	}
	switch verb {
	case "insert":
		return fmt.Sprintf("insert %d %s into %s", n, noun, table)
	case "delete":
		return fmt.Sprintf("delete %d %s from %s", n, noun, table)
	default:
		return fmt.Sprintf("%s %d %s in %s", verb, n, noun, table)
	}
}

// watchChangeSummary says what a held watch change does, naming the watches
// when the preview listed them.
func watchChangeSummary(actions []string, preview map[string]any) string {
	verb := "change"
	for _, action := range actions {
		if strings.HasSuffix(action, ".delete") {
			verb = "delete"
		}
	}
	if available, _ := preview["available"].(bool); !available {
		return fmt.Sprintf("%s watches (not previewed: %s)", verb, stringFromAny(preview["reason"]))
	}
	n := intFromAny(preview["rows"])
	noun := "watches"
	if n == 1 {
		noun = "watch"
	}
	var names []string
	sample, _ := preview["sample"].([]any)
	for _, row := range sample {
		if name := stringFromAny(mapFromAny(row)["name"]); name != "" && len(names) < 3 {
			names = append(names, name)
		}
	}
	summary := fmt.Sprintf("%s %d %s", verb, n, noun)
	if len(names) != 0 {
		summary += ": " + strings.Join(names, ", ")
		if n > len(names) {
			summary += fmt.Sprintf(" and %d more", n-len(names))
		}
	}
	return summary
}

// --- deciding -----------------------------------------------------------------

// This key isolates in-flight requests by the same ownership and version
// fields that the durable decision checks. It never authorizes the request.
type goalPreparationKey struct {
	account, owner, id, hash string
}

func (s *graphjinService) beginGoalPreparation(ctx context.Context, owner, id, hash string) (func(), error) {
	key := goalPreparationKey{workAccountID(ctx), owner, id, hash}
	active := &s.liveService().goalPreparations
	if _, busy := active.LoadOrStore(key, struct{}{}); busy {
		return nil, errGoalPreparing
	}
	return func() { active.Delete(key) }, nil
}

// decideApproval applies the user's decision. Only the owner decides, only a
// pending, unexpired proposal with the matching hash, and only while the
// owner still holds the write's capability; the exact stored query then runs
// once, as the owner.
func (s *graphjinService) decideApproval(ctx context.Context, id, decision, expectedHash string) (map[string]any, error) {
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, fmt.Errorf("deciding an approval needs a signed-in user")
	}
	decision = strings.ToLower(strings.TrimSpace(decision))
	resume, repair, check := decision == "resume", decision == "repair", decision == "check_commit"
	if decision != "approve" && decision != "reject" && !resume && !repair && !check {
		return nil, fmt.Errorf("gj_approval requires approve, reject, resume, repair or check_commit")
	}
	// A duplicate's first approval read can itself contend with the running
	// step when the store shares its SQLite source. Coordinate before that
	// read. A rejection, a resume or another replica still uses the durable
	// claim. No request can use this local reservation as authorization.
	earlyGoal := decision == "approve" && strings.HasPrefix(id, goalApprovalPrefix)
	if earlyGoal {
		if !s.approvalsEnabled() || isAgentCaller(ctx) || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) {
			return nil, errApprovalNotFound
		}
		release, err := s.beginGoalPreparation(ctx, ownerID, id, expectedHash)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	row, err := s.approvalRow(ctx, id)
	if err != nil {
		return nil, err
	}
	if row == nil || stringMapValue(row, "id") != id || stringMapValue(row, "owner_id") != ownerID || !s.workspaceRowAllowed(ctx, row) {
		return nil, errApprovalNotFound
	}
	goal := isGoalApproval(row)
	if check {
		if !approvalCanCheckCommit(row) || !s.approvalsEnabled() || isAgentCaller(ctx) ||
			!s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) {
			return nil, errApprovalNotFound
		}
	} else if repair {
		if _, ok := repairableGoal(row); !ok || storedApprovalWatchLease(row).policyGoal() {
			return nil, errApprovalDecided
		}
	} else if resume {
		if !goal {
			return nil, fmt.Errorf("only an interrupted goal can be resumed")
		}
		if stringMapValue(row, "status") != approvalStatusApproved && !canRetryBlueprint(row) {
			return nil, errApprovalDecided
		}
	} else if status := approvalStatus(row, time.Now().UTC()); status != approvalStatusPending {
		if status == approvalStatusExpired {
			_, _ = s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusExpired})
		}
		return nil, fmt.Errorf("approval %s is %s, not pending", id, status)
	}
	if strings.TrimSpace(expectedHash) == "" || expectedHash != stringMapValue(row, "hash") ||
		storedApprovalHash(row) != expectedHash {
		return nil, errApprovalStale
	}
	if reason, _ := ctx.Value(scenarioReasonKey{}).(string); reason != "" && (len(reason) > 512 || storedScenario(row) == nil || decision != "approve" && decision != "reject") {
		return nil, errors.New("decision_reason is available for scenario approval or rejection and must fit in 512 bytes")
	}
	if strings.HasPrefix(id, connectorApprovalPrefix) {
		return s.decideConnector(ctx, row, decision)
	}
	if strings.HasPrefix(id, accessApprovalPrefix) {
		return s.decidePermissionApproval(ctx, row, decision)
	}
	if (goal || stringMapValue(row, "expect_json") == metricExpectationRef || isDocumentApproval(id) || strings.HasPrefix(id, permissionApprovalPrefix)) && (!s.approvalsEnabled() || isAgentCaller(ctx) || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate)) {
		return nil, errApprovalNotFound
	}
	if strings.HasPrefix(id, maintenanceApprovalPrefix) {
		if decision == "reject" {
			return s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusRejected})
		}
		return s.decideDocumentEdit(ctx, row)
	}
	if decision == "reject" {
		settled, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusPending, status: approvalStatusRejected})
		if err == nil {
			s.continueAfterDecision(ctx, id)
		}
		return settled, err
	}
	// Document submissions share a prefix across operation kinds. Only
	// their stored query identifies a goal.
	if goal && decision == "approve" && !earlyGoal {
		release, err := s.beginGoalPreparation(ctx, ownerID, id, expectedHash)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	if isDocumentApproval(id) {
		if err := s.checkDocumentApproval(ctx, row); err != nil {
			return nil, err
		}
	}
	configChange := isConfigApproval(row)
	if configChange {
		// Only an admin, deciding for themselves, applies a configuration
		// change, and only the one they were shown.
		if err := s.checkConfigApproval(ctx, row); err != nil {
			return nil, err
		}
	}
	execCtx := s.approvalActor(ctx, row)
	if s.conf().AccessUsageDays > 0 {
		execCtx = withApprovalUsage(execCtx, row)
	}
	lease := storedApprovalWatchLease(row)
	if lease != nil && lease.Count != nil {
		// Resolve the owner's private assignment separately from the agent
		// context used to execute the approved data mutation.
		execCtx = context.WithValue(execCtx, countApprovalOwner{}, ctx)
	}
	if goal && lease != nil && lease.Blueprint == nil && !lease.policyGoal() {
		return nil, errApprovalWatchLease
	}
	if lease != nil && lease.Blueprint != nil && !goal {
		var guardErr error
		execCtx, guardErr = s.prepareBlueprintHold(ctx, execCtx, *lease.Blueprint)
		if guardErr != nil {
			return nil, guardErr
		}
	}
	if goal {
		if binding := goalTaskFromApproval(row); binding.ID != "" {
			pin, err := s.currentGoalTask(execCtx, ownerID, workAccountID(ctx), binding.ID)
			if err != nil || pin != binding.Pin {
				return nil, errApprovalStale
			}
		}
		if err := s.goalPermitted(execCtx); err != nil {
			return nil, err
		}
	}
	inspectOnly := false
	if !configChange {
		if err := s.approvalStillPermitted(execCtx, row); err != nil {
			// Once delegation ends the owner can reconcile existing receipts
			// under current goal rights, but cannot dispatch a remaining step.
			if !resume || lease == nil || lease.Blueprint == nil && !lease.policyGoal() || !errors.Is(err, errPermissionEnded) || !core.SourceAccessStillCurrent(ctx) {
				return nil, err
			}
			inspectOnly = true
		}
	}
	if goal && lease.policyGoal() && lease.Count.Scheduled {
		// Core binds the reviewed fingerprint to the planning identity.
		// Rebuild the watch's fixed-role identity after checking the signed-in
		// owner above. Browser-only claims cannot be added to a scheduled plan.
		role := stringMapValue(row, "owner_role")
		if !s.backgroundWorkspaceMember(ctx, ownerID, workAccountID(ctx), role) {
			return nil, errPermissionEnded
		}
		background := context.WithValue(context.WithValue(execCtx, core.UserIDRawKey, nil), core.UserIDProviderKey, nil)
		execCtx = s.ownerContext(background, ownerID, role, workAccountID(ctx))
		if execCtx.Err() != nil || !core.SourceAccessStillCurrent(execCtx) || s.goalPermitted(execCtx) != nil {
			return nil, errPermissionEnded
		}
	}
	if exp := expectationFromRow(row); exp != nil && exp.Metric != nil && !check {
		if _, err := s.currentMetricRead(execCtx, stringMapValue(row, "namespace"), exp); err != nil {
			return nil, errApprovalStale
		}
	}
	if repair {
		return s.reviewGoalRepair(ctx, execCtx, row)
	}
	if goal {
		return s.decideGoalApproval(ctx, execCtx, row, resume, inspectOnly)
	}
	if check {
		return s.checkApprovalCommit(ctx, execCtx, row)
	}
	if lease == nil && s.canReceiptApproval(execCtx, row) {
		return s.runReceiptedApproval(ctx, execCtx, row)
	}
	if storedScenario(row) != nil {
		return nil, errScenarioReceipt
	}
	if err := s.claimApproval(ctx, row); err != nil {
		return nil, err
	}
	status, resultJSON, errText := approvalStatusExecuted, "", ""
	if configChange {
		// Applied as the approving admin, not as the agent.
		status, resultJSON, errText = s.applyConfigApproval(ctx, row)
	} else {
		res, runErr := s.executeApprovalData(execCtx, row)
		if res != nil {
			raw, _ := json.Marshal(res)
			resultJSON = string(raw)
		}
		if runErr != nil {
			status, errText = approvalStatusFailed, runErr.Error()
		} else if res != nil && len(res.Errors) != 0 {
			status, errText = approvalStatusFailed, res.Errors[0].Message
		} else if strings.HasPrefix(id, documentApprovalPrefix) && len(resultRows(res)) != 1 {
			status, errText = approvalStatusFailed, "The form change could not be confirmed. Check the record before submitting again."
		}
	}
	settled, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusApproved, status: status, result: resultJSON, message: errText})
	if err == nil {
		if lease != nil && lease.Blueprint != nil {
			s.recordBlueprintHold(ctx, row, lease, status)
		}
		s.continueAfterDecision(ctx, id)
	}
	return settled, err
}

func (s *graphjinService) approvalActor(ctx context.Context, row map[string]any) context.Context {
	// A write a service-identity run proposed runs as that identity; the
	// owner only decides it. Either way it is the agent's write, so it gets no
	// more than the agent could do itself.
	execCtx := ctx
	if runAs := stringMapValue(row, "run_as_id"); runAs != "" {
		execCtx = s.runOwnerContext(ctx, stringMapValue(row, "owner_id"), stringMapValue(row, "run_as_role"), stringMapValue(row, "account_id"), runAs)
	}
	return withAgentCaller(execCtx)
}

// approvalStillPermitted re-checks, at decision time, everything that let the
// write be proposed: writes are still enabled and the owner still holds each
// capability the write needs.
func (s *graphjinService) approvalStillPermitted(ctx context.Context, row map[string]any) error {
	_, err := s.approvalPermission(ctx, row, storedApprovalWatchLease(row))
	return err
}

func (s *graphjinService) approvalPermission(ctx context.Context, row map[string]any, lease *approvalWatchLease) (*approvalCount, error) {
	reading, err := s.checkApprovalWatchLease(ctx, row, lease)
	if err != nil {
		return nil, err
	}
	if s.conf().Agent.ReadOnly || !s.conf().MCP.AllowMutations {
		return nil, fmt.Errorf("writes are disabled on this server, so the approval cannot run")
	}
	var actions []string
	_ = json.Unmarshal([]byte(stringMapValue(row, "actions")), &actions)
	profile := s.agentCapabilityProfile(ctx)
	for _, action := range actions {
		granted := false
		if profile != nil {
			for _, allowed := range profile.AllowedActions {
				if strings.EqualFold(allowed, action) {
					granted = true
					break
				}
			}
		}
		if !granted {
			return nil, fmt.Errorf("you no longer have %s, so the approval cannot run", action)
		}
	}
	return reading, nil
}

func (s *graphjinService) approvalRow(ctx context.Context, id string) (map[string]any, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("approvals", approvalStoreFields).Where(gql.Eq("id", id)).Limit(1))
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

type approvalChange struct {
	// For goal execution, compare the previous claim timestamp so a
	// superseded handler cannot settle a later attempt.
	prior, claimed  string
	from, status    string
	result, message string
	activity        []any
}

func (s *graphjinService) claimApproval(ctx context.Context, row map[string]any) error {
	change := approvalChange{from: approvalStatusPending, status: approvalStatusApproved}
	if strings.HasPrefix(stringMapValue(row, "id"), connectorApprovalPrefix) {
		// If the process stops after dispatch, never suggest resending the call.
		change.message = "Provider outcome unconfirmed. Check the provider before trying again."
	}
	if _, err := s.transitionApproval(ctx, row, change); err != nil {
		return err
	}
	// Waiting for a writer can consume the remaining proposal lifetime.
	if approvalStatus(row, time.Now().UTC()) == approvalStatusExpired {
		if _, err := s.transitionApproval(ctx, row, approvalChange{from: approvalStatusApproved, status: approvalStatusExpired}); err != nil {
			return err
		}
		return fmt.Errorf("approval %s expired before execution", stringMapValue(row, "id"))
	}
	return nil
}

func (s *graphjinService) transitionApproval(ctx context.Context, row map[string]any, change approvalChange) (map[string]any, error) {
	id := stringMapValue(row, "id")
	bound := stringMapValue(row, "origin") == "blueprint" || isDocumentApproval(id) || strings.HasPrefix(id, permissionApprovalPrefix) || strings.HasPrefix(id, connectorApprovalPrefix) || strings.HasPrefix(id, accessApprovalPrefix)
	final := change.status != approvalStatusApproved
	pending := 0
	if final && !bound && s.queuedBackground() && s.threadsEnabled() && !approvalContinuationsInline && change.status != approvalStatusExpired {
		pending = 1
	}
	if _, _, _, ok := s.artifactDB(); !ok {
		return nil, errApprovalNotFound
	}
	owner, account := stringMapValue(row, "owner_id"), stringMapValue(row, "account_id")
	now := storeNow()
	if change.claimed != "" {
		now = change.claimed
	}
	message := truncateUTF8(change.message, 4096)
	move := approvalMove{change.from, change.status}
	args := gql.Vars{"id": id, "hash": stringMapValue(row, "hash"), "owner": owner, "account": account,
		"decided": now, "result": change.result, "message": message, "pending": pending}
	if move.from == approvalStatusPending {
		args["waitUntil"], args["waitEnd"] = approvalWaitEnd(row, move.to, now)
	}
	// The successful transition and the future check are one durable
	// write. A crash after settlement must never lose the follow-up.
	var schedule map[string]any
	if change.status == approvalStatusExecuted && change.activity == nil {
		schedule = outcomeSchedule(row, time.Now())
		args["outcome_status"] = stringMapValue(schedule, "outcome_status")
		args["outcome_due_at"] = stringMapValue(schedule, "outcome_due_at")
	}
	if change.activity != nil {
		if len(change.activity) != len(activityFields) {
			return nil, errors.New("invalid approval activity")
		}
		for i, field := range activityFields {
			args["activity_"+field] = change.activity[i]
		}
	}
	// After dispatch use the independent settlement deadline. Retry only the
	// store operation, with the same activity key, never the provider request.
	limit := internalStoreSQLiteBusyMaxAttempts
	if change.from == approvalStatusApproved {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), approvalSettlementTimeout)
		defer cancel()
		// The deadline bounds retries even if a connection has a busy handler.
		limit = 0
	}
	name := move.action(change.activity != nil)
	// The decision note is written by the same conditional transition that
	// claims the review. A losing reviewer cannot overwrite it.
	if change.from == approvalStatusPending && (change.status == approvalStatusApproved || change.status == approvalStatusRejected) && storedScenario(row) != nil {
		name += "_scenario"
		details := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
		reason, _ := ctx.Value(scenarioReasonKey{}).(string)
		details["scenario_decision"] = scenarioDecision{At: now, Reason: strings.TrimSpace(reason)}
		args["scenarioSummary"] = mustMarshalString(details)
	}
	if change.prior != "" {
		name += "_goal"
		args["prior"] = change.prior
	}
	err := s.runStoreActionWithLimit(ctx, name, args, limit)
	if errors.Is(err, core.ErrMatchCount) {
		return nil, errApprovalDecided
	}
	if err != nil {
		return nil, err
	}
	// A claim can change the available action without changing the proposal
	// hash or touching a notification. Only the current owner needs this hint.
	s.consoleChanged(ctx, "reviews", account, owner)
	if !final {
		return nil, nil
	}
	s.markNotificationSeenByKey(ctx, owner, account, approvalPendingKey(id))
	settled := maps.Clone(row)
	maps.Copy(settled, schedule)
	settled["status"], settled["decided_at"], settled["result_json"], settled["error"] = change.status, now, change.result, message
	return approvalAPIRow(settled, time.Now().UTC()), nil
}

// approvalContinuationsInline runs continuations before decideApproval
// returns; tests set it to observe them. In production they run in the
// background, so a decision answers at once.
var approvalContinuationsInline = false

// continueAfterDecision resumes the work a held write came from. The thread
// it was proposed in gets a real turn (a run row, so a lost run is swept like
// any other), started from the decision: the agent sees the outcome and the
// original context, then verifies the effect, reports it, or proposes the
// next step. It runs as the approval's owner, never under the decider's
// request, which ends when the HTTP call does.
func (s *graphjinService) continueAfterDecision(ctx context.Context, approvalID string) {
	if !s.threadsEnabled() {
		return
	}
	ctx = context.WithoutCancel(ctx)
	row, err := s.approvalRow(ctx, approvalID)
	if err != nil || row == nil || stringMapValue(row, "thread_id") == "" {
		return
	}
	if approvalContinuationsInline {
		s.runApprovalContinuation(ctx, row)
		return
	}
	if s.queuedBackground() {
		_ = s.liveService().dispatch.enqueue(ctx, approvalRef(row), time.Time{})
		return
	}
	go s.runApprovalContinuation(ctx, row)
}

func (s *graphjinService) runApprovalContinuation(ctx context.Context, row map[string]any) {
	outcome := approvalOutcomeText(row)
	if outcome == "" {
		return
	}
	s.runApprovalTurn(ctx, row, approvalTurn{
		runID: "run_c_" + stringMapValue(row, "id"), display: approvalContinuationDisplay(row),
		instruction: approvalContinuationInstruction(row), fallback: outcome,
		notifyTitle: "The agent followed up on your decision", notifyKey: "continuation:" + stringMapValue(row, "id"),
	})
}

// approvalTurn is one turn GraphJin starts in an approval's thread: after
// its decision, or after its outcome check missed.
type approvalTurn struct {
	runID, display, instruction string
	// fallback is the reply when no model can run.
	fallback string
	// extra context beside the approval and its watch event.
	context map[string]any
	// notifyTitle is posted when the owner may not be in the thread (a
	// routine's or a delegated run's approval), or always when notifyAlways.
	notifyTitle, notifyKey string
	notifyAlways           bool
}

// runApprovalTurn runs an approval's follow-up turn in its thread, on the
// lead, as the identity that proposed it.
func (s *graphjinService) runApprovalTurn(ctx context.Context, row map[string]any, turn approvalTurn) {
	approvalID := stringMapValue(row, "id")
	threadID := stringMapValue(row, "thread_id")
	if threadID == "" {
		return
	}
	origin := runOrigin{
		Origin: approvalOriginContinuation, WatchID: stringMapValue(row, "watch_id"), EventID: stringMapValue(row, "event_id"),
		Profile: stringMapValue(row, "profile"), DelegatedBy: stringMapValue(row, "delegated_by"),
		RunAsID: stringMapValue(row, "run_as_id"), RunAsRole: stringMapValue(row, "run_as_role"),
	}
	accountID := stringMapValue(row, "account_id")
	ownerRole := stringMapValue(row, "owner_role")
	var runAs func(context.Context) context.Context
	if origin.RunAsID != "" {
		// The thread is the delegator's; the agent thinks and acts as the
		// service identity, as the run that proposed the write did.
		ownerRole = "user"
		runAs = func(c context.Context) context.Context {
			return withRunOrigin(s.runOwnerContext(c, stringMapValue(row, "owner_id"), origin.RunAsRole, accountID, origin.RunAsID), origin)
		}
	}
	ownerCtx := withRunOrigin(s.ownerContext(ctx, stringMapValue(row, "owner_id"), ownerRole, accountID), origin)
	agentCtx := ownerCtx
	if runAs != nil {
		agentCtx = runAs(ownerCtx)
	}
	if turn.runID == outcomeTurnID(approvalID) {
		if goal, e := s.threadGoal(ownerCtx, threadID, stringMapValue(row, "run_id")); e == nil {
			turn.instruction += " The original request for this approval was " + fmt.Sprintf("%q", stringMapValue(goal, "content")) + ". Use it to determine which records and changes are in scope. Respect subsequent corrections."
		}
	}
	reqContext := s.approvalContinuationContext(ownerCtx, row)
	for k, v := range turn.context {
		reqContext[k] = v
	}
	req := gjagent.Request{
		Instruction:  turn.instruction,
		Context:      reqContext,
		Capabilities: s.agentCapabilityProfile(agentCtx),
		// A reply here that says the change was made is reporting this
		// approval, not proposing a new one.
		ChangeAlreadyMade: turn.runID != outcomeTurnID(approvalID) && stringMapValue(row, "status") == approvalStatusExecuted,
	}
	opts := threadRunOptions{RunID: turn.runID, Display: turn.display, RunAs: runAs}
	if s.queuedBackground() {
		opts.Background = &backgroundTurn{ApprovalID: approvalID, Fallback: turn.fallback, NotifyTitle: turn.notifyTitle, NotifyKey: turn.notifyKey, NotifyAlways: turn.notifyAlways}
	}
	run, err := s.prepareWatchRoutineRun(ownerCtx, threadID, &req, opts)
	if err != nil {
		if s.log != nil && !errors.Is(err, errThreadNotFound) {
			s.log.Warnf("approval %s: turn %s in thread %s: %v", approvalID, turn.runID, threadID, err)
		}
		return
	}
	s.executeApprovalRun(ownerCtx, agentCtx, row, turn, run, req)
}

func (s *graphjinService) executeApprovalRun(ownerCtx, agentCtx context.Context, row map[string]any, turn approvalTurn, run *threadRun, req gjagent.Request) {
	origin := runOriginFrom(ownerCtx)
	threadID := run.threadID
	accountID := stringMapValue(row, "account_id")
	conf := agentConfigFromService(s.conf())
	// Derive this on both initial execution and recovery from the trusted
	// outcome event. A missed target is a new decision, not a confirmation.
	req.OutcomeMiss = turn.runID == outcomeTurnID(stringMapValue(row, "id"))
	if req.OutcomeMiss {
		req.ChangeAlreadyMade = false
	}
	timed := storedApprovalWatchLease(row) != nil
	if !timed && (origin.WatchID != "" || req.OutcomeMiss) {
		conf = watchRoutineAgentConfig(s.conf())
		// Its data agents start with the evidence of the table its change
		// touched.
		summary := mapFromAny(parseJSONValue(stringMapValue(row, "summary_json")))
		req.PrefetchCatalogIDs = s.catalogTableIDs(agentCtx, [][3]string{{stringFromAny(summary["database"]), "", stringFromAny(summary["table"])}})
	}
	var runner graphjinAgentRunner = staticAgentRunner{answer: turn.fallback}
	// A stale preview has a definitive answer. Record the existing failure
	// receipt in the same thread, including on recovery. A model must not
	// retry the write or turn the old decision into permission for a new one.
	stale := stringMapValue(row, "status") == approvalStatusFailed && stringMapValue(row, "error") == errTargetChanged.Error()
	if !stale && !timed {
		if built, err := s.agentEntryRunner(conf); err == nil {
			runner = continuationRunner{inner: built, fallback: turn.fallback}
		}
	}
	resp, _ := run.execute(ownerCtx, runner, req, s.watchRoutineSettle(req), nil)
	if turn.notifyAlways || origin.WatchID != "" || origin.DelegatedBy != "" {
		// The owner may not be in this thread.
		s.notify(ownerCtx, notification{
			OwnerID: stringMapValue(row, "owner_id"), AccountID: accountID, DelegatedBy: origin.DelegatedBy,
			Kind: notificationRoutineAnswer, Severity: notificationSeverityInfo,
			Title: turn.notifyTitle, Body: routineAnswerPreview(ownerCtx, resp.Answer),
			RefKind: "thread", RefID: threadID, Link: "/user/agent?thread=" + threadID,
			DedupeKey: turn.notifyKey,
		})
	}
}

// approvalSummaryText is the one-line summary of a stored approval row.
func approvalSummaryText(row map[string]any) string {
	return stringMapValue(mapFromAny(parseJSONValue(stringMapValue(row, "summary_json"))), "text")
}

// approvalOutcomeText is the plain outcome of a decision, which is also the
// reply when no model can run.
func approvalOutcomeText(row map[string]any) string {
	if message := goalFailureMessage(row); message != "" {
		return message
	}
	summary := approvalSummaryText(row)
	switch stringMapValue(row, "status") {
	case approvalStatusExecuted:
		return "Approved and applied: " + summary + "."
	case approvalStatusFailed:
		return "Approved, but the change failed and nothing was applied: " + stringMapValue(row, "error")
	case approvalStatusRejected:
		return "Rejected: " + summary + ". Nothing was changed."
	}
	return ""
}

// approvalContinuationDisplay is the thread line that starts the turn.
func approvalContinuationDisplay(row map[string]any) string {
	summary := approvalSummaryText(row)
	switch stringMapValue(row, "status") {
	case approvalStatusExecuted:
		return "Approved: " + summary
	case approvalStatusFailed:
		return "Approved, but it failed: " + summary
	default:
		return "Rejected: " + summary
	}
}

func approvalContinuationInstruction(row map[string]any) string {
	if message := goalFailureMessage(row); message != "" {
		if storedApprovalWatchLease(row).policyGoal() {
			return message + " Report the confirmed steps. The owner can check the original approval in Inbox. Only the original sequence is permitted."
		}
		if _, ok := repairableGoal(row); ok {
			return message + " Report the recorded outcome and point the owner to Find a replacement plan on the approval. Only the owner can review a replacement."
		}
		return message + " Report the recorded outcome. A changed route requires a new review."
	}
	summary := approvalSummaryText(row)
	switch stringMapValue(row, "status") {
	case approvalStatusExecuted:
		if exp := expectationFromRow(row); exp != nil {
			return "The change proposed earlier (" + summary + ") was approved and has been applied. The service will check " + exp.describe() + " separately. Confirm the change briefly, distinguish it from the pending outcome, and do not repeat it or schedule another check."
		}
		return "The change proposed earlier (" + summary + ") was approved and has been applied. " +
			"Confirm the effect from the data if that is quick, then tell the user in a sentence or two what changed. " +
			"If the earlier plan had a next step, carry it out or propose it."
	case approvalStatusFailed:
		return "The change proposed earlier (" + summary + ") was approved, but it failed and nothing was applied: " +
			stringMapValue(row, "error") + ". Tell the user briefly what went wrong and what they could do."
	default:
		return "The owner rejected the change proposed earlier (" + summary + "). Nothing was changed. " +
			"Acknowledge it in one sentence. Propose something else only if the situation clearly needs it."
	}
}

// approvalContinuationContext gives the continuation the decided approval and,
// for a routine, the watch event it ran for.
func (s *graphjinService) approvalContinuationContext(ctx context.Context, row map[string]any) map[string]any {
	approval := map[string]any{
		"id": row["id"], "status": row["status"], "summary": approvalSummaryText(row),
		"result": approvalPublicResult(row), "error": row["error"],
	}
	out := map[string]any{"_approval": approval}
	if eventID := stringMapValue(row, "event_id"); eventID != "" {
		if event, err := s.internalWatchEventStoreRow(ctx, eventID); err == nil && event != nil {
			out["_watch_events"] = []any{map[string]any{
				"id": eventID, "watch_id": stringMapValue(row, "watch_id"), "data_json": parseJSONValue(jsonMapString(event, "data_json")),
			}}
		}
	}
	return out
}

// staticAgentRunner answers with a fixed sentence: the outcome of a decision
// when no model is configured.
type staticAgentRunner struct{ answer string }

func (r staticAgentRunner) Run(context.Context, gjagent.Request) (gjagent.Response, error) {
	return gjagent.Response{Status: gjagent.StatusAnswered, Answer: r.answer}, nil
}

// continuationRunner falls back to the plain outcome when the model fails,
// so the decision always reaches the thread.
type continuationRunner struct {
	inner    graphjinAgentRunner
	fallback string
}

func (r continuationRunner) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	resp, err := r.inner.Run(ctx, req)
	if err != nil || strings.TrimSpace(resp.Answer) == "" {
		return gjagent.Response{Status: gjagent.StatusAnswered, Answer: r.fallback, TraceID: resp.TraceID, Usage: resp.Usage}, nil
	}
	return resp, nil
}

// approvalStatus is the row's status, reading a lapsed pending proposal as
// expired.
func approvalStatus(row map[string]any, now time.Time) string {
	status := stringMapValue(row, "status")
	if status == approvalStatusPending {
		if expires, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "expires_at")); err == nil && now.After(expires) {
			return approvalStatusExpired
		}
	}
	return status
}

func approvalAPIRow(row map[string]any, now time.Time) map[string]any {
	var variables any
	if id := stringMapValue(row, "id"); !strings.HasPrefix(id, maintenanceApprovalPrefix) && !strings.HasPrefix(id, accessApprovalPrefix) {
		variables = parseJSONValue(stringMapValue(row, "variables_json"))
	}
	summary := parseJSONValue(stringMapValue(row, "summary_json"))
	if details, ok := summary.(map[string]any); ok {
		delete(details, "target_digest")
		delete(details, "metric_expectation")
		delete(details, "outcome_scope")
		delete(details, "scenario_decision")
		delete(details, "scenario_checks")
		delete(details, "usage_actor")
		if lease, ok := details["watch_lease"].(map[string]any); ok {
			delete(lease, "blueprint")
			delete(lease, "count")
		}
	}
	return configApprovalAPIView(row, map[string]any{
		"id": row["id"], "thread_id": row["thread_id"], "run_id": row["run_id"],
		"query": row["query"], "variables": variables, "namespace": row["namespace"],
		"decision_history": nil, "summary": summary, "preview": parseJSONValue(stringMapValue(row, "preview_json")),
		"hash": row["hash"], "status": approvalStatus(row, now),
		"result": approvalPublicResult(row), "error": row["error"],
		"created_at": row["created_at"], "expires_at": row["expires_at"], "decided_at": row["decided_at"],
		"owner_id": row["owner_id"],
		"origin":   row["origin"], "watch_id": row["watch_id"], "event_id": row["event_id"], "profile": row["profile"],
		"decided_by": row["decided_by"], "delegated_by": row["delegated_by"],
		"expect": approvalExpectAPI(row), "outcome": approvalOutcomeAPI(row),
	})
}

// approvalExpectAPI is a row's expectation for readers, or nil.
func approvalExpectAPI(row map[string]any) any {
	exp := expectationFromRow(row)
	if exp == nil {
		return nil
	}
	if exp.Metric != nil {
		m := exp.Metric
		return map[string]any{"metric_id": m.ID, "name": m.Name, "unit": m.Unit, "op": exp.Op, "value": m.Target, "baseline": m.Before, "within_hours": exp.WithinHours, "text": exp.describe()}
	}
	out := map[string]any{"query": exp.Query, "path": exp.Path, "op": exp.Op, "value": exp.Value, "within_hours": exp.WithinHours, "text": exp.describe()}
	if exp.Baseline != nil {
		out["baseline"] = *exp.Baseline
	}
	return out
}

// approvalOutcomeAPI is a row's outcome check, or nil before one is due.
func approvalOutcomeAPI(row map[string]any) any {
	status := stringMapValue(row, "outcome_status")
	if status == "" {
		return nil
	}
	if p := storedScenario(row); p != nil && p.Request.Monitor != nil {
		// The authorized decision history owns the readings. Do not expose
		// a claim token or imply the primary value describes all measures.
		view := map[string]any{"status": status, "due_at": row["outcome_due_at"]}
		if status != outcomeChecking {
			view["checked_at"] = row["outcome_checked_at"]
		}
		return view
	}
	return map[string]any{
		"status": status, "value": stringMapValue(row, "outcome_value"),
		"due_at": stringMapValue(row, "outcome_due_at"), "checked_at": stringMapValue(row, "outcome_checked_at"),
	}
}

// --- GraphQL root -------------------------------------------------------------

type approvalControlPlane struct {
	service *graphjinService
}

func (h approvalControlPlane) ManagedQueryTables() []core.ManagedTable {
	if h.service == nil || !h.service.approvalsEnabled() {
		return nil
	}
	return []core.ManagedTable{managedTable(approvalsRootTable, []core.ManagedColumn{
		cpCol("id", "text", true), cpCol("thread_id", "text", false), cpCol("run_id", "text", false),
		cpCol("query", "text", false), cpCol("variables", "json", false), cpCol("namespace", "text", false),
		cpCol("summary", "json", false), cpCol("preview", "json", false), cpCol("hash", "text", false),
		cpCol("status", "text", false), cpCol("result", "json", false), cpCol("error", "text", false),
		cpCol("created_at", "text", false), cpCol("expires_at", "text", false), cpCol("decided_at", "text", false),
		cpCol("decision_history", "json", false), cpCol("decision_reason", "text", false), cpCol("decision", "text", false), cpCol("expected_hash", "text", false),
	})}
}

func (h approvalControlPlane) ManagedMutationTables() []string {
	if h.service == nil || !h.service.approvalsEnabled() {
		return nil
	}
	return []string{approvalsRootTable}
}

func (h approvalControlPlane) ExecuteManagedQuery(ctx context.Context, req core.ManagedQueryRequest) (json.RawMessage, error) {
	markResponsePrivate(ctx)
	out := make(map[string]any, len(req.Roots))
	for _, root := range req.Roots {
		rows, err := h.service.listApprovals(ctx)
		if err != nil {
			return nil, err
		}
		out[root.FieldName] = filterRows(applyManagedQuery(rows, root), root.Fields)
	}
	return json.Marshal(out)
}

// listApprovals is the caller's own proposals, newest first. Approvals are
// personal: not even an admin reads another person's.
func (s *graphjinService) listApprovals(ctx context.Context) ([]map[string]any, error) {
	ownerID, ok := artifactUserID(ctx)
	if !ok {
		return nil, nil
	}
	filter := gql.Eq("owner_id", ownerID)
	if s.workspaceDirectory != nil {
		filter = workOwnerScope(ctx, ownerID)
	}
	rows, err := s.internalStoreAllRows(ctx, s.storeQuery("approvals", approvalStoreFields).Where(filter))
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]map[string]any, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		if stringMapValue(rows[i], "owner_id") == ownerID && s.workspaceRowAllowed(ctx, rows[i]) && s.permissionApprovalReadable(ctx, rows[i]) {
			out = append(out, s.authorizedApproval(ctx, rows[i], now))
		}
	}
	return out, nil
}

func (h approvalControlPlane) ExecuteManagedMutation(ctx context.Context, req core.ManagedMutationRequest) (json.RawMessage, error) {
	out := make(map[string]any, len(req.Roots))
	for _, root := range req.Roots {
		if root.Operation != "update" {
			return nil, fmt.Errorf("gj_approval rows are created by the agent; decide one with update: { decision, expected_hash }")
		}
		for field := range root.Input {
			if field != "decision" && field != "expected_hash" && field != "decision_reason" {
				return nil, fmt.Errorf("gj_approval %s is server-managed; send decision, expected_hash and optionally decision_reason", field)
			}
		}
		id := stringWhere(root.Where, "id")
		if id == "" {
			return nil, fmt.Errorf("gj_approval update needs where: { id: { eq: ... } }")
		}
		decisionCtx := context.WithValue(ctx, scenarioReasonKey{}, stringInput(root.Input, "decision_reason", ""))
		row, err := h.service.decideApproval(decisionCtx, id, stringInput(root.Input, "decision", ""), stringInput(root.Input, "expected_hash", ""))
		if err != nil {
			return nil, err
		}
		out[root.FieldName] = filterRow(row, root.Fields)
	}
	return json.Marshal(out)
}

// --- REST ---------------------------------------------------------------------

// AgentApprovals serves the caller's write approvals:
//
//	GET  /api/v1/agent/approvals       the caller's approvals, newest first
//	GET  /api/v1/agent/approvals/{id}  one approval
//	POST /api/v1/agent/approvals/{id}  decide it: {"decision": "approve"|"reject"|"resume"|"repair"|"check_commit", "hash": "..."}
func (s1 *HttpService) AgentApprovals(ah auth.HandlerFunc, ns *string) http.Handler {
	return apiV1Handler(s1, ns, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s := s1.Load().(*graphjinService)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		if !s.approvalsEnabled() {
			writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": "write approvals are disabled"})
			return
		}
		if err := s.checkGraphJinInitialized(); err != nil {
			renderErr(w, err)
			return
		}
		ctx := s.applyIdentityContext(r.Context())
		if _, ok := artifactUserID(ctx); !ok {
			writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": "approvals require a signed-in user"})
			return
		}
		id := strings.Trim(strings.TrimPrefix(r.URL.Path, routeAgentApprovals), "/")
		chat := r.URL.Query().Get("view") == "chat"
		if chat && !consoleSameOrigin(r) {
			writeApprovalResult(w, nil, errApprovalNotFound)
			return
		}
		switch {
		case id == "" && r.Method == http.MethodGet:
			rows, err := s.listApprovals(ctx)
			writeApprovalResult(w, map[string]any{"approvals": rows}, err)
		case id != "" && r.Method == http.MethodGet:
			if chat {
				view, err := s.loadChatApproval(ctx, id, r.URL.Query().Get("thread"), r.URL.Query().Get("message"))
				writeApprovalResult(w, view, err)
				return
			}
			rows, err := s.listApprovals(ctx)
			for _, row := range rows {
				if stringMapValue(row, "id") == id {
					writeApprovalResult(w, row, err)
					return
				}
			}
			writeApprovalResult(w, nil, errApprovalNotFound)
		case id != "" && r.Method == http.MethodPost:
			var body struct {
				Decision string `json:"decision"`
				Reason   string `json:"decision_reason"`
				Hash     string `json:"hash"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
				writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": "body must be {\"decision\": \"approve\"|\"reject\"|\"resume\"|\"repair\"|\"check_commit\", \"hash\": \"...\"}"})
				return
			}
			if chat {
				q := r.URL.Query()
				if q.Get("message") == "" || !s.nativeSystemRootAccess(ctx, approvalsRootTable, systemActionUpdate) {
					writeApprovalResult(w, nil, errApprovalNotFound)
					return
				}
				view, err := s.loadChatApproval(ctx, id, q.Get("thread"), q.Get("message"))
				if err != nil || view.Legacy || strings.EqualFold(strings.TrimSpace(body.Decision), "approve") && !view.CanApprove {
					if err == nil {
						err = errApprovalStale
					}
					writeApprovalResult(w, nil, err)
					return
				}
			}
			row, err := s.decideApproval(context.WithValue(ctx, scenarioReasonKey{}, body.Reason), id, body.Decision, body.Hash)
			writeApprovalResult(w, row, err)
		default:
			writeJSONStatus(w, http.StatusMethodNotAllowed, map[string]any{"error": "use GET to read approvals and POST /api/v1/agent/approvals/{id} to decide one"})
		}
	}), ah)
}

func writeApprovalResult(w http.ResponseWriter, data any, err error) {
	switch {
	case err == nil:
		writeJSONStatus(w, http.StatusOK, data)
	case errors.Is(err, errApprovalNotFound):
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": err.Error()})
	case errors.Is(err, errApprovalStale), errors.Is(err, errApprovalDecided), errors.Is(err, errGoalPreparing), errors.Is(err, core.ErrGoalRecovery), errors.Is(err, core.ErrReviewedDataChanged), errors.Is(err, errApprovalCommitUnconfirmed):
		writeJSONStatus(w, http.StatusConflict, map[string]any{"error": err.Error()})
	default:
		writeJSONStatus(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
	}
}
