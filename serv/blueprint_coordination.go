package serv

import (
	"context"
	"database/sql"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

// Commit each role's private task with its side of the versioned review.
// A competing answer that loses the revision check leaves no orphan task.
func (s *graphjinService) commitProtocolTask(ctx context.Context, q humanReview, provider bool) error {
	db, kind, ok := s.threadDB()
	if !ok {
		return errProtocol
	}
	owner, _ := artifactUserID(ctx)
	a := *q.Blueprint
	actor, role := a.Request.protocolActor, "Shipping"
	if provider {
		d, _ := protocolDefinition(a.Request.Check)
		actor, role = a.Provider, d.Role
	}
	id := "task:bp_" + documentHash(q.ID, q.Version, role)[:32]
	goal := role + " · " + q.Question
	snapshot := mustMarshalString(map[string]any{"review": q.ID, "role": role, "actor": actor})
	saved, err := storeWithBusyRetry(ctx, kind, func() (humanReview, error) {
		next, payload := q, a
		next.Blueprint = &payload
		err := storeTransaction(ctx, db, kind, func(tx *sql.Tx) error {
			c := withAccessTx(withStoreTx(ctx, tx), db, tx)
			if !provider && a.Workflow != nil && a.Workflow.Origin != nil {
				member, ok := c.Value(workspaceContextKey{}).(workspaceMembership)
				if !ok || s.workspaceDirectory.db != db {
					return errBlueprintTeam
				}
				if err := s.workspaceDirectory.lockMembershipChange(c, tx, member.ID, 0); err != nil {
					return err
				}
				if !s.workflowStartCurrent(c, q.Namespace, a.Workflow) {
					return errBlueprintTeam
				}
			}
			if _, err := newTaskControlPlane(s).saveTask(c, core.ManagedMutationRoot{Operation: "insert", Input: map[string]any{"goal": goal, "snapshot_json": snapshot}}, id); err != nil {
				return err
			}
			row, err := s.internalTaskStoreRow(c, id)
			pin := taskReviewPin(row, owner, q.Account)
			if err != nil || pin == "" || !core.SourceAccessStillCurrent(c) || !time.Now().Before(q.Expires) {
				return errProtocol
			}
			if provider {
				parent, err := s.internalTaskStoreRow(c, q.TaskID)
				if err != nil || taskReviewPin(parent, q.Owner, q.Account) != q.WorkPin {
					return errProtocol
				}
				payload.Child, payload.ChildPin = id, pin
			} else {
				next.TaskID, next.WorkPin = id, pin
			}
			if err := s.persistReview(c, &next); err != nil {
				return err
			}
			if !provider && a.Workflow != nil {
				return recordBlueprintAdoption(c, s.blueprintStore(), q.Namespace, a.Workflow.Origin)
			}
			return nil
		})
		return next, err
	})
	if err != nil {
		return err
	}
	s.markTaskChanged("Blueprint team check")
	s.consoleChanged(ctx, "reviews", q.Account, "")
	s.recordTaskReview(s.ownerContext(ctx, q.Owner, accountRoleUser, q.Account), saved)
	if provider {
		s.reviewNotice(ctx, saved)
	}
	return s.bumpArtifactRevision(ctx, "tasks")
}

func (s *graphjinService) requestProtocol(ctx context.Context, ns string, r protocolRequest, action, proof string) (protocolResult, error) {
	return s.requestWorkflowProtocol(ctx, ns, r, action, proof, nil)
}

func (s *graphjinService) requestWorkflowProtocol(ctx context.Context, ns string, r protocolRequest, action, proof string, workflow *workflowBlueprintBinding) (protocolResult, error) {
	pin := s.protocolBinding(ctx, ns, r)
	if pin == "" {
		return protocolResult{}, errProtocol
	}
	user, _ := artifactUserID(ctx)
	account := workAccountID(ctx)
	id := "question_" + reviewKey("blueprint", account, user, ns, r.Source, r.Subject, r.Check)
	if workflow != nil {
		id = "question_" + reviewKey("blueprint", id, documentHash(workflow))
	}
	old, err := s.loadReview(ctx, id)
	if err != nil {
		return protocolResult{}, err
	}
	now := time.Now().UTC()
	version := ""
	if old != nil {
		if old.Blueprint == nil || !old.owned(ctx) || old.Namespace != ns {
			return protocolResult{}, errProtocol
		}
		if (old.Status == reviewWaiting || old.Status == reviewReady) && now.Before(old.Expires) {
			if old.Blueprint.Binding != pin {
				return protocolResult{}, errProtocol
			}
			return protocolResult{ID: id, Decision: "existing", Summary: "This dispatch already has a check in your Inbox."}, nil
		}
		version = old.Version
	}
	d, _ := protocolDefinition(r.Check)
	question := d.Question + " for dispatch " + r.Subject + "?"
	expected := s.blueprintProof(ctx, ns, "ask", id, version, pin)
	if action == "prepare" {
		return protocolResult{Review: expected, Decision: "review", Summary: question + " The selected team will receive the dispatch number. The request expires in 24 hours."}, nil
	}
	if proof != expected {
		return protocolResult{}, errProtocol
	}
	q := humanReview{ID: id, Version: version, Namespace: ns, Owner: user, Account: account, Group: r.Team, Route: r.Team, Question: question, Status: reviewWaiting, ManualOnly: true, Created: now, Expires: now.Add(24 * time.Hour), Blueprint: &protocolReview{Request: r, Binding: pin}}
	q.Blueprint.Workflow = workflow
	if old != nil {
		q.LabelScope = old.LabelScope
	}
	if err := s.commitProtocolTask(ctx, q, false); err != nil {
		return protocolResult{}, err
	}
	return protocolResult{ID: id, Decision: "sent", Summary: "Sent to the team. Follow the check in your Inbox."}, nil
}

func (s *graphjinService) coordinateBlueprint(ctx context.Context, ns, action, proof string, in protocolInput) (protocolResult, error) {
	var empty protocolResult
	if !s.protocolsAllowed(ctx) {
		return empty, errProtocol
	}
	switch action {
	case "propose_hold", "propose_escalation":
		return s.proposeBlueprintAction(ctx, ns, action, in)
	case "suggest":
		return s.suggestProtocol(ctx, ns, in)
	case "prepare", "ask":
		return s.requestProtocol(ctx, ns, in.protocolRequest, action, proof)
	}
	q, err := s.loadReview(ctx, in.ID)
	now := time.Now().UTC()
	if err != nil || q == nil || q.Blueprint == nil || q.Namespace != ns || q.Account != workAccountID(ctx) || q.Version != in.Version || q.Blueprint.Request.Subject != in.Subject || !now.Before(q.Expires) {
		return empty, errProtocol
	}
	user, _ := artifactUserID(ctx)
	a := q.Blueprint
	d, ok := protocolDefinition(a.Request.Check)
	if !ok {
		return empty, errProtocol
	}
	switch action {
	case "withdraw":
		if !(q.owned(ctx) && (q.Status == reviewWaiting || q.Status == reviewReady) || q.Status == reviewReady && user == q.Decider && s.protocolReviewer(ctx, *q)) {
			return empty, errProtocol
		}
		q.Status = reviewCancelled
		q.addEvent("withdraw", user, "", now)
		if err := s.saveReview(ctx, q); err != nil {
			return empty, err
		}
		s.recordTaskReview(s.ownerContext(ctx, q.Owner, accountRoleUser, q.Account), *q)
		if user != q.Owner {
			s.reviewNotice(ctx, *q)
		}
		return protocolResult{Decision: "withdrawn", Summary: "This check can no longer be used."}, nil
	case "evaluate", "answer":
		if q.Status != reviewWaiting || !s.protocolReviewer(ctx, *q) {
			return empty, errProtocol
		}
		owner := s.ownerContext(ctx, q.Owner, accountRoleUser, q.Account)
		if !s.protocolRequester(owner, *q) {
			return empty, errProtocol
		}
		a.Provider, a.Reference, a.Confirmed = in.protocolActor, in.Reference, in.Confirmed
		verdict, evidence := s.protocolEvidence(ctx, *q)
		if evidence == "" || !core.SourceAccessStillCurrent(owner) {
			return empty, errProtocol
		}
		expected := s.blueprintProof(ctx, ns, "answer", q.Version, evidence)
		if action == "evaluate" {
			return protocolResult{Decision: verdict, Summary: protocolSummary(d, verdict), Review: expected}, nil
		}
		if proof != expected {
			return empty, errProtocol
		}
		a.Evidence, a.Verdict = evidence, verdict
		q.Decider, q.Status = user, reviewReady
		if until := now.Add(15 * time.Minute); until.Before(q.Expires) {
			q.Expires = until
		}
		q.addEvent("answer", user, "", now)
		if err := s.commitProtocolTask(ctx, *q, true); err != nil {
			return empty, err
		}
		return protocolResult{Decision: "answered", Summary: "Shared the result with Shipping."}, nil
	case "check":
		if q.Status != reviewReady || !s.protocolRequester(ctx, *q) {
			return empty, errProtocol
		}
		provider := s.ownerContext(ctx, q.Decider, accountRoleUser, q.Account)
		if provider.Err() != nil || !s.protocolReviewer(provider, *q) {
			return empty, errProtocol
		}
		verdict, evidence := s.protocolEvidence(provider, *q)
		child, err := s.internalTaskStoreRow(provider, a.Child)
		if err != nil || a.ChildPin == "" || taskReviewPin(child, q.Decider, q.Account) != a.ChildPin {
			return empty, errProtocol
		}
		if evidence == "" || evidence != a.Evidence || verdict != a.Verdict {
			return empty, errProtocol
		}
		// Re-read the revision after the business query in case of withdrawal.
		current, err := s.loadReview(ctx, q.ID)
		if err != nil || current == nil || current.Version != q.Version || !s.reviewWorkCurrent(ctx, *q) || !time.Now().Before(q.Expires) || !core.SourceAccessStillCurrent(ctx) || !core.SourceAccessStillCurrent(provider) {
			return empty, errProtocol
		}
		return protocolResult{Decision: verdict, Summary: protocolSummary(d, verdict)}, nil
	}
	return empty, errProtocol
}
