package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

const (
	conversationRequestFields = "id account_id scope_key owner_id conversation_id message_id bot_id audience generation input state version changed_at due_at deadline attempts"
	conversationLease         = 90 * time.Second
	conversationDeadline      = 5 * time.Minute
)

var (
	errConversationRequestDone = errors.New("This request has already finished.")
	errConversationBot         = errors.New("This bot is unavailable here. Refresh or send the message without a bot.")
	errConversationCapacity    = errors.New("Too many bot requests are waiting. Try again shortly.")
	conversationRequestCols    = storecols.ConversationRequests
	setConversationRequest     = mustStoreDocument(gql.From(conversationRequestCols).
					Where(conversationRequestCols.ID.EqParam("v6"), conversationRequestCols.AccountID.EqParam("v7"), conversationRequestCols.Version.EqParam("v8")).
					Update(storeBindings(conversationRequestCols.State, conversationRequestCols.Version, conversationRequestCols.ChangedAt,
			conversationRequestCols.DueAt, conversationRequestCols.Attempts)).Returning("affected_rows"))
)

type conversationRequestView struct {
	ID        string `json:"id"`
	MessageID string `json:"message_id"`
	Bot       string `json:"bot_id"`
	BotName   string `json:"bot_name,omitempty"`
	State     string `json:"state"`
	Version   int64  `json:"version,string"`
}

type conversationJob struct {
	conversationRequestView
	room, scope, account, owner, audience, generation string
	due, deadline, changed                            int64
	attempts                                          int64
	input                                             conversationInput
}

type conversationInput struct {
	Role, Scope, Grant, Config, BotStamp, BotName string
}

type conversationProof struct {
	Publication             string `json:",omitempty"`
	Config, Label, BotStamp string
	Reads                   []core.AuditFragment
	Labels                  map[string]string `json:",omitempty"`
}

func conversationJobFrom(row map[string]any) conversationJob {
	j := conversationJob{
		conversationRequestView: conversationRequestView{
			ID: stringMapValue(row, "id"), MessageID: stringMapValue(row, "message_id"), Bot: stringMapValue(row, "bot_id"),
			State: stringMapValue(row, "state"), Version: int64MapValue(row, "version"),
		},
		room: stringMapValue(row, "conversation_id"), scope: stringMapValue(row, "scope_key"), account: stringMapValue(row, "account_id"),
		owner: stringMapValue(row, "owner_id"), audience: stringMapValue(row, "audience"), generation: stringMapValue(row, "generation"),
		due: int64MapValue(row, "due_at"), deadline: int64MapValue(row, "deadline"), changed: int64MapValue(row, "changed_at"), attempts: int64MapValue(row, "attempts"),
	}
	_ = json.Unmarshal([]byte(stringMapValue(row, "input")), &j.input)
	j.BotName = j.input.BotName
	return j
}

func (s *graphjinService) conversationRequests(v conversationView) gql.Query {
	return s.storeQuery("conversation_requests", conversationRequestFields).
		Where(gql.Eq("account_id", v.account), gql.Eq("scope_key", v.scope), gql.Eq("conversation_id", v.ID))
}

func (s *graphjinService) conversationRequestViews(ctx context.Context, v conversationView, ids []string, after int64) ([]conversationRequestView, error) {
	result := []conversationRequestView{}
	if len(ids) == 0 && after < 0 {
		return result, nil
	}
	pred := gql.In("message_id", ids)
	if after >= 0 {
		delta := gql.Gt("changed_at", after)
		if len(ids) == 0 {
			pred = delta
		} else {
			pred = gql.Or(pred, delta)
		}
	}
	rows, err := s.internalStoreAllRowsOrdered(ctx, s.conversationRequests(v).Where(pred, gql.Lte("changed_at", v.Revision)), "id")
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return result, nil
	}
	postIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		postIDs = append(postIDs, stringMapValue(row, "message_id"))
	}
	// Preserve the join cutoff for requests attached to older posts.
	posts, err := s.internalStoreAllRows(ctx, s.storeQuery("conversation_posts", "id").
		Where(workOwnerScope(ctx, v.OwnerID), gql.Eq("conversation_id", v.ID), gql.Gt("seq", v.joined), gql.In("id", postIDs)))
	if err != nil {
		return nil, err
	}
	visible := make(map[string]bool, len(posts))
	for _, post := range posts {
		visible[stringMapValue(post, "id")] = true
	}
	// A participant can read human posts without being assigned a
	// particular bot. Do not disclose its name or ID through a status.
	stamps := make(map[string]string)
	for _, row := range rows {
		j := conversationJobFrom(row)
		if !visible[j.MessageID] {
			continue
		}
		stamp, ok := stamps[j.Bot]
		if !ok {
			_, stamp = s.conversationProfile(ctx, j.Bot, j.owner)
			stamps[j.Bot] = stamp
		}
		if stamp != "" && stamp == j.input.BotStamp {
			result = append(result, j.conversationRequestView)
		}
	}
	return result, nil
}

func (s *graphjinService) conversationProfile(ctx context.Context, id, initiator string) (*gjagent.ProfileInstructions, string) {
	if !s.nativeSystemRootAccess(ctx, artifactsRootTable, systemActionRead) {
		return nil, ""
	}
	// A primary bot has a stable speaker ID. The shared worker gets
	// no private instructions, memory, extensions or Home conversation.
	if initiator != "" && id == primaryBotID(workAccountID(ctx), initiator) {
		return &gjagent.ProfileInstructions{Name: "Primary bot"}, reviewKey("primary/v1", id)
	}
	row, err := s.visibleProfileRow(ctx, id)
	viewer, _ := artifactUserID(ctx)
	if err != nil || row == nil || (stringMapValue(row, "tier") != annotationTierApproved && (viewer != initiator || stringMapValue(row, "owner_id") != initiator)) ||
		stringMapValue(row, "target_ref") != "" || readProfileMetadata(row).RunsAs == profileRunsAsService {
		return nil, ""
	}
	p := s.botInstructions(ctx, row)
	if p == nil || len(p.ExtensionIDs) > 0 || !core.SourceAccessStillCurrent(ctx) {
		return nil, ""
	}
	return p, reviewKey(id, stringMapValue(row, "revision"), jsonText(p))
}

func (s *graphjinService) queueConversationRequest(ctx context.Context, v conversationView, msg conversationMessage, bot string) (conversationRequestView, error) {
	if !validReviewText(bot, 191) || !v.activeBot(bot) {
		return conversationRequestView{}, errConversationBot
	}
	label, err := activeLabel(ctx)
	if err != nil || label.key == "" {
		return conversationRequestView{}, errConversationBot
	}
	p, stamp := s.conversationProfile(ctx, bot, v.Me)
	if p == nil {
		return conversationRequestView{}, errConversationBot
	}
	in := conversationInput{Role: runtimeRoleClass(ctx), Scope: chatScope(ctx), Config: s.conf().storeVersion, BotStamp: stamp, BotName: p.Name}
	// Reconstructible role and grant are required before accepting a durable request.
	owner, grant, err := s.chatOwnerContext(ctx, chatInput{Owner: v.Me, Account: v.account, Role: in.Role})
	if err != nil || grant == "" || chatScope(owner) != in.Scope || s.conversationScope(owner) != v.scope || localAccountInstance(owner) != localAccountInstance(ctx) {
		return conversationRequestView{}, errConversationBot
	}
	in.Grant = grant
	pending, err := s.internalStoreRows(ctx, s.conversationRequests(v).Where(gql.In("state", []string{"queued", "running"})).Limit(16))
	if err != nil {
		return conversationRequestView{}, err
	}
	if len(pending) >= 16 {
		return conversationRequestView{}, errConversationCapacity
	}
	r := conversationRequestView{ID: reviewKey("conversation_request", msg.ID, bot), MessageID: msg.ID, Bot: bot, BotName: p.Name, State: "queued", Version: 1}
	now := time.Now()
	err = s.insertStoreRow(ctx, "conversation_requests", map[string]any{
		"id": r.ID, "account_id": v.account, "owner_id": v.Me, "scope_key": v.scope, "conversation_id": v.ID,
		"message_id": msg.ID, "bot_id": bot, "state": "queued", "version": 1, "audience": v.Version, "generation": v.generation,
		"input": jsonText(in), "due_at": now.UnixMilli(), "deadline": now.Add(conversationDeadline).UnixMilli(), "changed_at": v.Revision + 1,
	})
	return r, err
}

func (s *graphjinService) updateConversationRequest(ctx context.Context, tx *sql.Tx, v conversationView, r conversationJob, state string, due, attempts int64) error {
	_, kind, _ := s.threadDB()
	stmt := storeStatement(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, setConversationRequest)
	res, err := stmt.Exec(ctx, tx, state, r.Version+1, v.Revision+1, due, attempts, r.ID, r.account, r.Version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return errConversationBusy
	}
	return err
}

func (s *graphjinService) conversationChangeRequest(ctx context.Context, v conversationView, id string, version int64, state string) (conversationJob, error) {
	rows, err := s.internalStoreRows(ctx, s.conversationRequests(v).
		Where(gql.Eq("id", id), gql.Eq("owner_id", v.Me), gql.Eq("generation", v.generation)).Limit(1))
	if err != nil {
		return conversationJob{}, err
	}
	if len(rows) != 1 {
		return conversationJob{}, errThreadNotFound
	}
	j := conversationJobFrom(rows[0])
	if j.Version != version || j.State != "queued" && j.State != "running" {
		return j, errConversationRequestDone
	}
	if state == "replaced" && v.Version != j.audience {
		return j, errConversationChanged
	}
	tx := ctx.Value(internalStoreTxKey{}).(*sql.Tx)
	return j, s.updateConversationRequest(ctx, tx, v, j, state, 0, j.attempts)
}

func (s *graphjinService) stopConversationRequest(ctx context.Context, room, request string, version int64) error {
	if !s.shareManagerAllowed(ctx) {
		return errThreadNotFound
	}
	return s.conversationTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		v, err := s.conversationFor(ctx, room)
		if err != nil {
			return err
		}
		if err := s.moveConversation(ctx, tx, v, v.Head, v.Version); err != nil {
			return err
		}
		_, err = s.conversationChangeRequest(ctx, v, request, version, "cancelled")
		if err == nil && !core.SourceAccessStillCurrent(ctx) {
			return errConversationBusy
		}
		return err
	})
}

// The store is the pending queue. Every replica can wake its workers, and
// compare-and-set claims keep execution independent of the sending request.
func (s *graphjinService) startConversationWorkers(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	s.addCloseFn(cancel)
	s.conversationSignals = make(chan string, 128)
	s.revisionConsumerWG.Add(1)
	go func() {
		defer s.revisionConsumerWG.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case key := <-s.conversationSignals:
				s.revisionChanged(ctx, key)
			}
		}
	}()
	if s.dispatch != nil && s.dispatch.workers == 0 {
		return
	}
	s.conversationWake = make(chan struct{}, 1)
	for range 4 {
		s.revisionConsumerWG.Add(1)
		go func() {
			defer s.revisionConsumerWG.Done()
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for ctx.Err() == nil {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				case <-s.conversationWake:
				}
				for ctx.Err() == nil && s.runNextConversationRequest(ctx) {
				}
			}
		}()
	}
}

func (s *graphjinService) signalConversationWork() {
	select {
	case s.liveService().conversationWake <- struct{}{}:
	default:
	}
}

func (s *graphjinService) loadConversationJobRoom(ctx context.Context, j conversationJob) (conversationView, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("conversations", "owner_id head access_version revision").
		Where(gql.Eq("id", j.room), gql.Eq("scope_key", j.scope), gql.Eq("account_id", j.account)).Limit(1))
	if err != nil || len(rows) != 1 {
		return conversationView{}, errThreadNotFound
	}
	r := rows[0]
	return conversationView{ID: j.room, OwnerID: stringMapValue(r, "owner_id"), Version: stringMapValue(r, "access_version"),
		Revision: int64MapValue(r, "revision"), Head: int64MapValue(r, "head"), account: j.account, scope: j.scope}, nil
}

func (s *graphjinService) claimConversationRequest(ctx context.Context, j conversationJob) (conversationJob, error) {
	var next conversationJob
	err := s.conversationTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		v, err := s.loadConversationJobRoom(ctx, j)
		if err != nil {
			return err
		}
		rows, err := s.internalStoreRows(ctx, s.conversationRequests(v).Where(gql.Eq("id", j.ID)).Limit(1))
		if err != nil || len(rows) != 1 {
			return errThreadNotFound
		}
		current := conversationJobFrom(rows[0])
		now := time.Now().UnixMilli()
		if current.Version != j.Version || current.due > now || current.State != "queued" && current.State != "running" {
			return errConversationRequestDone
		}
		state, due, attempts := "running", now+conversationLease.Milliseconds(), current.attempts+1
		if now >= current.deadline || current.attempts >= 3 {
			state, due, attempts = "expired", 0, current.attempts
		} else if current.audience != v.Version {
			state, due, attempts = "withheld", 0, current.attempts
		}
		if err := s.moveConversation(ctx, tx, v, v.Head, v.Version); err != nil {
			return err
		}
		if err := s.updateConversationRequest(ctx, tx, v, current, state, due, attempts); err != nil {
			return err
		}
		current.State, current.Version, current.due, current.attempts = state, current.Version+1, due, attempts
		next = current
		return nil
	})
	if err == nil {
		s.signalConversationRoom(j.scope, j.room)
	}
	return next, err
}

func (s *graphjinService) runNextConversationRequest(ctx context.Context) bool {
	if s.gj() == nil || !s.sharingEnabled() || s.conf().artifactSourceReadOnly() {
		return false
	}
	defer s.useRuntime()()
	rows, err := s.internalStoreRows(ctx, s.storeQuery("conversation_requests", conversationRequestFields).
		Where(gql.In("state", []string{"queued", "running"}), gql.Lte("due_at", time.Now().UnixMilli())).
		OrderBy(gql.Asc("due_at"), gql.Asc("id")).Limit(8))
	if err != nil {
		return false
	}
	for _, row := range rows {
		j, err := s.claimConversationRequest(ctx, conversationJobFrom(row))
		if err != nil {
			continue
		}
		if j.State == "running" {
			s.signalConversationWork()
			s.executeConversationRequest(ctx, j, s.runConversationBot)
		}
		return true
	}
	return false
}

type conversationBotRun func(context.Context, conversationJob, string, *gjagent.ProfileInstructions, conversationReaders) (string, conversationProof)

type conversationAnswer struct {
	text  string
	proof conversationProof
}

type conversationResult struct {
	shared, private conversationAnswer
}

func (s *graphjinService) executeConversationRequest(ctx context.Context, j conversationJob, run conversationBotRun) {
	deadline := time.UnixMilli(min(j.deadline, j.due-5000))
	execution, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	result := s.conversationAnswers(execution, j, run)
	if ctx.Err() == nil {
		state := "withheld"
		if result.shared.text != "" {
			state = "answered"
		} else if execution.Err() != nil {
			state = "failed"
		}
		if err := s.settleConversationRequest(ctx, j, state, result); err != nil && !errors.Is(err, errConversationRequestDone) && s.log != nil {
			s.log.Warnf("could not settle conversation request %s: %v", j.ID, err)
		}
	}
}

func (s *graphjinService) conversationAnswers(ctx context.Context, j conversationJob, run conversationBotRun) conversationResult {
	var result conversationResult
	actor := s.conversationJobActor(ctx, j)
	if actor == nil {
		return result
	}
	v, err := s.conversationFor(actor, j.room)
	if err != nil || v.Version != j.audience || !v.activeBot(j.Bot) || v.generation != j.generation {
		return result
	}
	p, stamp := s.conversationProfile(actor, j.Bot, j.owner)
	if p == nil || stamp != j.input.BotStamp {
		return result
	}
	members, err := s.conversationMembers(actor, v)
	if err != nil {
		return result
	}
	rows, err := s.internalStoreRows(actor, s.conversationPosts(actor, v).
		Where(gql.Eq("id", j.MessageID), gql.Eq("author_id", j.owner), gql.Gt("seq", v.joined)).Limit(1))
	if err != nil || len(rows) != 1 {
		return result
	}
	question := stringMapValue(rows[0], "content")
	room, sharedOK := s.conversationReaders(actor, v, members, j)
	one, privateOK := s.conversationReaders(actor, v, []conversationMember{{ID: j.owner}}, j)
	if !privateOK {
		return result
	}
	// No private run for a uniform audience. Otherwise run independently
	// so neither model can see the other model's queries, text or errors.
	var extra chan conversationAnswer
	if !sharedOK || room.mixed() {
		extra = make(chan conversationAnswer, 1)
		go func() {
			job := j
			job.ID = reviewKey(j.ID, "private")
			text, proof := run(actor, job, question, p, one)
			extra <- conversationAnswer{text, proof}
		}()
	}
	if sharedOK {
		prompt := question
		if extra != nil {
			prompt = "Answer only the parts supported by the available data. Omit unavailable parts without mentioning permissions or other answers.\n" + question
		}
		text, proof := run(actor, j, prompt, p, room)
		proof.Labels = room.labels
		if text != "" && s.conversationProofAllowed(actor, j, room, proof, true) {
			result.shared = conversationAnswer{text, proof}
		}
	}
	if extra != nil {
		a := <-extra
		if a.text != "" && a.text != result.shared.text && s.conversationProofAllowed(actor, j, one, a.proof, true) {
			// Avoid a second paraphrase when every dependency of the
			// requester's answer was available to the room. Never promote
			// that answer to the shared timeline.
			if result.shared.text == "" || !room.canRead(actor, s, a.proof.Reads) {
				result.private = a
			}
		}
	}
	return result
}

func (r conversationReaders) canRead(actor context.Context, s *graphjinService, reads []core.AuditFragment) bool {
	for _, viewer := range r.contexts {
		if !s.collaborationAccess(actor, viewer, false).allowsBot(reads) {
			return false
		}
	}
	return len(r.contexts) != 0
}

func (s *graphjinService) conversationJobActor(ctx context.Context, j conversationJob) context.Context {
	actor, grant, err := s.chatOwnerContext(ctx, chatInput{Account: j.account, Owner: j.owner, Role: j.input.Role})
	if err != nil || grant == "" || grant != j.input.Grant || chatScope(actor) != j.input.Scope ||
		j.input.Config != s.conf().storeVersion || s.conversationScope(actor) != j.scope || !s.conversationAllowed(actor) {
		return nil
	}
	return actor
}

func (s *graphjinService) settleConversationRequest(ctx context.Context, j conversationJob, state string, result conversationResult) error {
	err := s.conversationTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		v, err := s.loadConversationJobRoom(ctx, j)
		if err != nil {
			return err
		}
		now := time.Now().UnixMilli()
		if now >= j.due {
			return errConversationRequestDone
		}
		pinned, err := s.internalStoreRows(ctx, s.conversationRequests(v).Where(gql.Eq("id", j.ID), gql.Eq("version", j.Version), gql.Eq("state", "running")).Limit(1))
		if err != nil {
			return err
		}
		if len(pinned) != 1 {
			return errConversationRequestDone
		}
		outcome := state
		var actor context.Context
		var shared, private bool
		if result.shared.text != "" || result.private.text != "" {
			actor = s.conversationJobActor(ctx, j)
			if actor != nil && v.Version == j.audience && now < j.deadline {
				active, err := s.conversationFor(actor, v.ID)
				if err == nil && active.activeBot(j.Bot) && active.generation == j.generation {
					if result.shared.text != "" {
						members, err := s.conversationMembers(actor, active)
						if err != nil {
							return err
						}
						room, ok := s.conversationReaders(actor, active, members, j)
						shared = ok && s.conversationProofAllowed(actor, j, room, result.shared.proof, false)
					}
					if result.private.text != "" {
						one, ok := s.conversationReaders(actor, active, []conversationMember{{ID: j.owner}}, j)
						private = ok && s.conversationProofAllowed(actor, j, one, result.private.proof, false)
					}
				}
			}
		}
		if outcome == "answered" && !shared {
			outcome = "withheld"
		}
		head := v.Head
		if outcome == "answered" {
			head++
		}
		if err := s.moveConversation(ctx, tx, v, head, v.Version); err != nil {
			return err
		}
		if err := s.updateConversationRequest(ctx, tx, v, j, outcome, 0, j.attempts); err != nil {
			return err
		}
		if private {
			if err := s.storePrivateConversationReply(actor, j, result.private); err != nil {
				return err
			}
		}
		if outcome != "answered" {
			return nil
		}
		msg := conversationMessage{ID: reviewKey(j.ID, "reply"), Seq: head, AuthorID: j.owner, BotID: j.Bot,
			ReplyTo: j.MessageID, RequestID: j.ID, Content: result.shared.text, evidence: jsonText(result.shared.proof)}
		return s.insertConversationPost(actor, v, msg, "")
	})
	if err == nil {
		s.signalConversationRoom(j.scope, j.room)
	}
	return err
}
