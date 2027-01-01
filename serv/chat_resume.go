package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
)

func chatScope(ctx context.Context) string {
	scope := workspaceScope(ctx)
	roles, _ := ctx.Value(core.IdentityRolesKey).([]string)
	if len(roles) == 0 {
		roles = []string{runtimeRoleClass(ctx)}
	}
	management, _ := ctx.Value(installationAuthorityKey{}).(string)
	return reviewKey(fmt.Sprint(ctx.Value(core.UserIDKey)), management, runtimeRoleClass(ctx), jsonText(roles), jsonText(identityVarsFromContext(ctx)), scope.version, scope.label, jsonText(scope.sources))
}

// Reconstruct the data identity using the current installation records. The
// work record stores a fingerprint of the caller's effective scope, never a
// bearer token or a bag of claims that could be replayed as authority.
func (s *graphjinService) chatOwner(in chatInput) (context.Context, string, error) {
	if in.Background != nil {
		return s.backgroundOwner(in)
	}
	return s.chatOwnerContext(context.Background(), in)
}

func (s *graphjinService) chatOwnerContext(ctx context.Context, in chatInput) (context.Context, string, error) {
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{})
	ctx = context.WithValue(ctx, core.IdentityRolesKey, []string{})
	ctx = context.WithValue(ctx, installationAuthorityKey{}, "")
	ctx = context.WithValue(ctx, localAccountInstanceKey{}, "")
	ctx = context.WithValue(ctx, localAccountKey{}, "")
	person, role, err := s.localWorkLogin(ctx, in.Owner, in.Account)
	if err != nil {
		return nil, "", err
	}
	if person != nil {
		ctx = context.WithValue(ctx, localAccountKey{}, person.ID)
		ctx = context.WithValue(ctx, localAccountInstanceKey{}, person.InstanceID)
		ctx = context.WithValue(ctx, localAccountEmailKey{}, person.Email)
		ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{core.UserEmailVar: person.Email})
		if s.workspaceDirectory != nil {
			g, err := s.workspaceDirectory.grant(ctx, in.Owner, in.Account)
			if err != nil {
				return nil, "", err
			}
			g.principal.localRole = s.localAccountRole(person)
			if person.Role == accountRoleAdmin {
				ctx = context.WithValue(ctx, installationAuthorityKey{}, s.installationAdminRoleName())
			}
			ctx = s.workspaceContext(ctx, g.principal, g.member)
		} else {
			ctx = context.WithValue(ctx, core.UserIDKey, person.ID)
			ctx = context.WithValue(ctx, core.UserRoleKey, role)
			ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]any{"user_id": person.ID, core.UserEmailVar: person.Email})
			ctx = s.applyIdentityContext(ctx)
		}
		return ctx, reviewKey(person.InstanceID, fmt.Sprint(person.SessionsAfter), role), nil
	}
	// Fixed account labels and explicit background delegations can be checked
	// offline. Identity-derived roles and groups require a fresh login.
	var current string
	if s.workspaceDirectory != nil {
		g, err := s.workspaceDirectory.grant(ctx, in.Owner, in.Account)
		if err != nil {
			return nil, "", err
		}
		if g.principal.localID != "" {
			return nil, "", errChatAccess
		}
		if r, fixed := s.configuredWorkspaceRole(ctx, g.member); fixed {
			current = r
		}
	}
	if current == "" {
		current = s.delegatedReviewRole(ctx, humanReview{Owner: in.Owner, Account: in.Account, Namespace: in.Namespace})
	}
	if current == "" || current != in.Role {
		return nil, "", errChatAccess
	}
	ctx = s.ownerContext(ctx, in.Owner, current, in.Account)
	return ctx, reviewKey(in.Owner, in.Account, current), ctx.Err()
}

func (s *graphjinService) executeChatDelivery(ctx context.Context, ref workRef) taskqueue.Outcome {
	j := s.chatJournal(ref.ID)
	if j == nil || !s.threadsEnabled() || s.conf().artifactSourceReadOnly() {
		return taskqueue.Outcome{Err: errors.New("chat store unavailable")}
	}
	token, stamp, ok := strings.Cut(ref.Version, ".")
	lease, err := strconv.ParseInt(stamp, 10, 64)
	if !ok || err != nil || token == "" {
		return taskqueue.Outcome{Permanent: true, Err: errors.New("invalid chat lease")}
	}
	if delay := time.Until(time.UnixMilli(lease)); delay > 0 {
		return taskqueue.Outcome{Err: errors.New("chat lease still active"), RetryAfter: delay}
	}
	var in chatInput
	var thread, status string
	var pending bool
	err = j.txn(ctx, func(tx *sql.Tx) error {
		res, err := j.st.statement(privateResumeRun).Exec(ctx, tx, j.token, j.deadline(), j.id, token, lease, chatInputKind, j.id, hashString(s.reviewNamespace(ctx)))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errChatFenced
		}
		var data []byte
		err = j.st.statement(privateInputData).Row(ctx, tx, chatInputKind, j.id).Scan(&thread, &data)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(data, &in); err != nil {
			return err
		}
		status, err = j.runStatus(withStoreTx(ctx, tx))
		if err != nil {
			return err
		}
		var nPending int
		err = j.st.statement(privateCountPending).Row(ctx, tx, chatStepKind, j.id).Scan(&nPending)
		pending = nPending != 0
		return err
	})
	if errors.Is(err, errChatFenced) {
		return taskqueue.Outcome{}
	}
	if err != nil {
		return taskqueue.Outcome{Err: fmt.Errorf("chat claim failed: %w", err)}
	}
	row, err := s.threadStoreRow(ctx, thread)
	if err != nil || row == nil {
		return taskqueue.Outcome{Err: errors.New("chat thread unavailable")}
	}
	row = in.effectiveThread(row)
	run := &threadRun{document: in.Document, s: s, thread: row, threadID: thread, runID: j.id, inputs: in.Inputs, journal: j}
	// Reads from completed workers precede this process's audit recorder.
	run.inputs.ReviewedInputs = false
	stop := func(reason error) taskqueue.Outcome {
		resp := gjagent.Response{Status: gjagent.StatusError, Answer: reason.Error()}
		state := runStatusFailed
		if status == runStatusCancelRequested && !pending {
			state = runStatusCancelled
			resp = gjagent.Response{Status: state, Answer: "Stopped."}
		}
		if _, err := j.finish(ctx, run, state, reason.Error(), resp, ""); err != nil && !errors.Is(err, errChatFenced) {
			return taskqueue.Outcome{Err: errors.New("chat settlement failed")}
		}
		return taskqueue.Outcome{}
	}
	if pending {
		return stop(errChatUncertain)
	}
	if status == runStatusCancelRequested {
		return stop(context.Canceled)
	}
	owner, grant, err := s.chatOwner(in)
	if err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, errChatAccess) {
		return taskqueue.Outcome{Err: errors.New("chat owner lookup unavailable")}
	}
	if err != nil {
		return stop(errChatAccess)
	}
	req, warm, err := s.validateChatOwner(owner, grant, in, row, j.id)
	if err != nil {
		return stop(err)
	}
	if err := j.verifyReceipts(backgroundAgent(owner)); err != nil {
		switch {
		case errors.Is(err, errChatFenced):
			return taskqueue.Outcome{}
		case errors.Is(err, errChatAccess), errors.Is(err, errChatUncertain):
			return stop(err)
		default:
			return taskqueue.Outcome{Err: errChatUnavailable}
		}
	}
	j.distribute = true
	j.authorized = s.checkRunGrant(in)
	owner = withWatchCreatedRecorder(owner)
	if in.Background != nil {
		return s.resumeBackgroundRun(ctx, owner, in, run, req)
	}
	// A streaming lead uses Ax's streaming execution path on every attempt.
	if in.Stream && in.Document == nil && !threadHasSource(row) {
		req.OnAnswer = func(string, bool) {}
	}
	conf := agentConfigFromService(s.conf())
	if threadHasSource(row) || in.Document != nil && !in.Document.Edit {
		conf = readOnlyAgentConfig(conf)
	}
	runner, err := s.agentRunnerBeforeBudget(conf)
	if err != nil {
		return stop(errors.New("chat runner unavailable"))
	}
	if in.MCP {
		_, err = s.executeMCPThread(owner, run, req, warm, runner, time.Now())
	} else {
		work := s.chatExecutor(owner, run, req, warm, runner, in.Choice, time.Now())
		_, err = work(nil)
	}
	if !run.committed && !errors.Is(err, errChatFenced) {
		return taskqueue.Outcome{Err: errChatUnavailable}
	}
	return taskqueue.Outcome{}
}

// Retain a turn-only selection without changing the saved thread default.
func (in chatInput) effectiveThread(row map[string]any) map[string]any {
	if in.BotID != "" && row != nil {
		row = cloneMap(row)
		row["profile"] = in.BotID
	}
	return row
}

// A remote delegate uses the same grant, source, profile and task checks as
// a replacement lead. Redis never supplies an identity or a permission.
func (s *graphjinService) validateChatOwner(owner context.Context, grant string, in chatInput, row map[string]any, runID string) (gjagent.Request, taskWarmStart, error) {
	if in.Grant == "" || in.Grant != grant || in.Config != s.conf().storeVersion || chatScope(owner) != in.Scope || !matchesThreadOwner(row, in.Owner, in.Account) || stringMapValue(row, "active_run_id") != runID || in.Namespace != s.reviewNamespace(owner) || in.MCP && s.conf().mcpDisabled() {
		return gjagent.Request{}, taskWarmStart{}, errChatAccess
	}
	req := in.Request
	if in.Document != nil && (in.Document.Binding == "" || in.Background != nil || in.MCP || s.bindDocumentChat(owner, row, &req, in.Document) != nil) {
		return gjagent.Request{}, taskWarmStart{}, errChatAccess
	}
	req.Operating = in.Operating
	req.Capabilities = s.agentCapabilityProfile(owner)
	if content, err := s.threadSource(owner, row); err != nil || threadHasSource(row) && jsonText(content) != jsonText(req.Context["inbox_item"]) {
		return gjagent.Request{}, taskWarmStart{}, errChatAccess
	}
	if profile, err := s.resolveThreadBot(owner, row); err != nil || jsonText(profile) != jsonText(in.Profile) {
		return gjagent.Request{}, taskWarmStart{}, errChatAccess
	} else {
		req.Profile = profile
	}
	if req.Profile != nil {
		version, err := s.botMemoryVersion(owner, stringMapValue(row, "profile"), in.Background == nil && !in.MCP)
		if err != nil || version != in.BotMemoryVersion {
			return gjagent.Request{}, taskWarmStart{}, errChatAccess
		}
	}
	if in.Background != nil {
		a, _ := owner.Value(backgroundAuthorityKey{}).(*backgroundAuthority)
		if a == nil || a.review != nil && a.review.resumeRun() != runID || a.approval != nil && stringMapValue(a.approval, "thread_id") != stringMapValue(row, "id") || in.Background.Routine && watchRoutineRunID(a.event.ID) != runID {
			return gjagent.Request{}, taskWarmStart{}, errChatAccess
		}
		return req, taskWarmStart{}, nil
	}
	history := req.History
	warm, err := s.resolveAgentTaskContext(owner, &req)
	req.History = history
	if err != nil || warm.reviewPin != in.TaskPin || jsonText(warm.history) != jsonText(in.TaskHistory) {
		return gjagent.Request{}, taskWarmStart{}, errChatAccess
	}
	return req, warm, nil
}
