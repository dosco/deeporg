package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

const (
	conversationPageSize   = 50
	conversationMaxPeople  = maxCollaborators
	conversationPostFields = "id seq author_id bot_id client_id send_digest reply_to request_id mentions content evidence created_at"
)

var (
	errConversationChanged  = errors.New("The participants changed. Review who can see this message before sending.")
	errConversationInvalid  = errors.New("Check the recipients, reply and message.")
	errConversationBusy     = errors.New("The conversation is busy. Try again.")
	errConversationConflict = errors.New("This send ID already belongs to another message.")
)

type conversationView struct {
	roster     []conversationBot
	Bots       []conversationBot `json:"bots,omitempty"`
	PrimaryBot string            `json:"primary_bot_id,omitempty"`
	ID         string            `json:"id"`
	Title      string            `json:"title"`
	OwnerID    string            `json:"owner_id"`
	Me         string            `json:"me"`
	Version    string            `json:"version"`
	Head       int64             `json:"head,string"`
	Revision   int64             `json:"revision,string"`
	account    string
	scope      string
	Seen       int64                     `json:"seen,string"`
	Members    []conversationMember      `json:"members,omitempty"`
	Messages   []conversationMessage     `json:"messages"`
	Requests   []conversationRequestView `json:"requests"`
	More       bool                      `json:"more,omitempty"`
	Earlier    bool                      `json:"earlier,omitempty"`
	Reset      bool                      `json:"reset,omitempty"`
	Withdrawn  []conversationMessage     `json:"withdrawn,omitempty"`
	joined     int64
	generation string
}

type conversationMember struct {
	joined int64
	ID     string `json:"id"`
	Name   string `json:"name"`
}

type conversationMessage struct {
	ID        string   `json:"id"`
	Seq       int64    `json:"seq,string"`
	AuthorID  string   `json:"author_id,omitempty"`
	BotID     string   `json:"bot_id,omitempty"`
	ClientID  string   `json:"client_id,omitempty"`
	ReplyTo   string   `json:"reply_to,omitempty"`
	RequestID string   `json:"request_id,omitempty"`
	Mentions  []string `json:"mentions,omitempty"`
	Content   string   `json:"content"`
	CreatedAt string   `json:"created_at,omitempty"`
	evidence  string
}

type conversationSend struct {
	ClientID       string   `json:"client_id"`
	Audience       string   `json:"audience_version"`
	Content        string   `json:"content"`
	ReplyTo        string   `json:"reply_to"`
	Mentions       []string `json:"notify_members"`
	Bots           []string `json:"ask_bots"`
	Replace        string   `json:"replace_request"`
	ReplaceVersion int64    `json:"replace_version,string"`
}

type conversationReceipt struct {
	Message   conversationMessage       `json:"message"`
	Requests  []conversationRequestView `json:"requests"`
	Duplicate bool                      `json:"duplicate,omitempty"`
}

func (s *graphjinService) conversationScope(ctx context.Context) string {
	return reviewKey("conversation", workAccountID(ctx), s.reviewNamespace(ctx))
}

func (s *graphjinService) conversationAllowed(ctx context.Context) bool {
	return s.sharingEnabled() && workAccountID(ctx) != "" && !isAgentCaller(ctx) &&
		s.canReadThreadSource(ctx) && core.SourceAccessStillCurrent(ctx)
}

func conversationRevisionKey(scope, id string) string {
	return reviewKey("conversation-revision", scope, id)
}

func (s *graphjinService) signalConversationRoom(scope, id string) {
	live := s.liveService()
	key := conversationRevisionKey(scope, id)
	live.revisions.changed(key)
	select {
	case live.conversationSignals <- key:
	default:
		// The committed revision remains available for reconciliation.
	}
}

var (
	conversationRevisionInsert = mustStoreRows(insertColumns(revisionCols.Table, revisionCols.Domain, revisionCols.Revision).
					IgnoreConflict(revisionCols.Domain))
	roomCols    = storecols.Conversations
	roomMembers = storecols.ConversationMembers
	roomPosts   = storecols.ConversationPosts

	// Read the membership and current head together. A reinstated member
	// starts at a new joined_seq even if their account grant never changed.
	myConversations = gql.Rows(roomMembers).As("m").
			Join("inner", roomCols, "c", gql.At("c",
			gql.Match(roomCols.ID, "eq", gql.Ref("m", roomMembers.ConversationID)),
			gql.Match(roomCols.OwnerID, "eq", gql.Ref("m", roomMembers.OwnerID)),
			gql.Match(roomCols.AccountID, "eq", gql.Ref("m", roomMembers.AccountID)))).
		Where(gql.At("m", gql.Match(roomMembers.MemberID, "eq", gql.Param("v1")), gql.Match(roomMembers.AccountID, "eq", gql.Param("v2"))),
			gql.At("c", gql.Match(roomCols.ScopeKey, "eq", gql.Param("v3")))).
		OrderBy(gql.Desc("c.updated_at"), gql.Desc("c.id")).
		Select(rowField("c", roomCols.ID), rowField("c", roomCols.Title), rowField("c", roomCols.OwnerID), rowField("c", roomCols.AccessVersion), rowField("c", roomCols.Head), rowField("c", roomCols.Revision), rowField("m", roomMembers.JoinedSeq), rowField("m", roomMembers.SeenSeq), rowField("m", roomMembers.Generation), rowField("c", roomCols.BotRoster))
	listRooms = mustStoreRows(myConversations)
	getRoom   = mustStoreRows(myConversations.Where(gql.At("c", gql.Match(roomCols.ID, "eq", gql.Param("v4")))))
	// Checking both the sequence and audience revision makes joining and
	// sending linearisable without holding a database lock during a bot run.
	changeRoom = mustStoreDocument(gql.From(roomCols).
			Where(roomCols.ID.EqParam("v5"), roomCols.AccountID.EqParam("v6"), roomCols.OwnerID.EqParam("v7"), roomCols.ScopeKey.EqParam("v8"), roomCols.Revision.EqParam("v9"), roomCols.AccessVersion.EqParam("v10")).
			Update(storeBindings(roomCols.Head, roomCols.AccessVersion, roomCols.Revision, roomCols.UpdatedAt)).Returning("affected_rows"))
)

func (s *graphjinService) conversationHeads(ctx context.Context, id string) ([]conversationView, error) {
	me, ok := artifactUserID(ctx)
	db, kind, enabled := s.threadDB()
	if !ok || !enabled || !s.sharingEnabled() || workAccountID(ctx) == "" || isAgentCaller(ctx) || !s.canReadThreadSource(ctx) {
		return nil, fmt.Errorf("conversation list scope: %w", errThreadNotFound)
	}
	if ctx.Value(internalStoreTxKey{}) == nil && !core.SourceAccessStillCurrent(ctx) {
		return nil, fmt.Errorf("conversation access changed: %w", errThreadNotFound)
	}
	doc, args := listRooms, []any{me, workAccountID(ctx), s.conversationScope(ctx)}
	if id != "" {
		doc, args = getRoom, append(args, id)
	}
	return storeWithBusyRetry(ctx, kind, func() ([]conversationView, error) {
		stmt := storeStatement(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, doc)
		var runner interface {
			QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		} = db
		if tx, ok := ctx.Value(internalStoreTxKey{}).(*sql.Tx); ok {
			runner = tx
		}
		rows, err := stmt.Query(ctx, runner, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []conversationView{}
		for rows.Next() {
			v := conversationView{Me: me, account: workAccountID(ctx), scope: s.conversationScope(ctx), Messages: []conversationMessage{}}
			var roster sql.NullString
			if err := rows.Scan(&v.ID, &v.Title, &v.OwnerID, &v.Version, &v.Head, &v.Revision, &v.joined, &v.Seen, &v.generation, &roster); err != nil {
				return nil, err
			}
			if roster.String != "" && json.Unmarshal([]byte(roster.String), &v.roster) != nil {
				return nil, errConversationChanged
			}
			out = append(out, v)
		}
		return out, rows.Err()
	})
}

func (s *graphjinService) conversationMember(ctx context.Context, id string) (conversationMember, error) {
	m := conversationMember{ID: id}
	grant, err := s.workspaceDirectory.grant(ctx, id, workAccountID(ctx))
	if errors.Is(err, sql.ErrNoRows) {
		return m, errThreadNotFound
	}
	if err != nil {
		return m, err
	}
	m.Name = strings.TrimSpace(grant.member.Name)
	if grant.principal.localID != "" {
		person, err := s.grantLogin(ctx, grant)
		if err != nil {
			return m, err
		}
		if person == nil {
			return m, errThreadNotFound
		}
		if m.Name == "" {
			m.Name, _, _ = strings.Cut(person.Email, "@")
		}
	}
	if m.Name == "" {
		m.Name = "Member " + id
	}
	return m, nil
}

func (s *graphjinService) conversationFor(ctx context.Context, id string) (conversationView, error) {
	if id == "" {
		return conversationView{}, errThreadNotFound
	}
	heads, err := s.conversationHeads(ctx, id)
	if err != nil {
		return conversationView{}, err
	}
	if len(heads) != 1 {
		return conversationView{}, fmt.Errorf("conversation membership: %w", errThreadNotFound)
	}
	v := heads[0]
	if _, err := s.conversationMember(ctx, v.OwnerID); err != nil {
		return conversationView{}, err
	}
	return v, nil
}

func (s *graphjinService) conversationMembers(ctx context.Context, v conversationView) ([]conversationMember, error) {
	rows, err := s.internalStoreRows(ctx, s.storeQuery("conversation_members", "member_id joined_seq").
		Where(workOwnerScope(ctx, v.OwnerID), gql.Eq("conversation_id", v.ID)).OrderBy(gql.Asc("member_id")).Limit(conversationMaxPeople))
	if err != nil {
		return nil, err
	}
	var result []conversationMember
	for _, row := range rows {
		m, err := s.conversationMember(ctx, stringMapValue(row, "member_id"))
		if errors.Is(err, errThreadNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		m.joined = int64MapValue(row, "joined_seq")
		result = append(result, m)
	}
	return result, nil
}

func (s *graphjinService) conversationTransaction(ctx context.Context, change func(context.Context, *sql.Tx) error) error {
	db, kind, ok := s.threadDB()
	if !ok {
		return errThreadNotFound
	}
	if kind == "sqlite" || kind == "sqlite3" {
		// Avoid simultaneous deferred SQLite transactions all trying to
		// upgrade read snapshots. Across processes the CAS and busy retry
		// still protect the append.
		s.liveService().conversationSQLiteWrites.Lock()
		defer s.liveService().conversationSQLiteWrites.Unlock()
	}
	for attempts := 0; attempts < 16; attempts++ {
		_, err := storeWithBusyRetry(ctx, kind, func() (bool, error) {
			return true, storeTransactionWithOptions(ctx, db, kind, nil, func(txCtx context.Context, tx *sql.Tx) error {
				return change(withAccessTx(withStoreTx(txCtx, tx), db, tx), tx)
			})
		})
		if err == nil || ctx.Err() != nil {
			return err
		}
		if !errors.Is(err, errConversationBusy) && !((kind == "sqlite" || kind == "sqlite3") && isInternalStoreSQLiteBusyError(err)) {
			return err
		}
		if e := waitInternalStoreSQLiteRetry(ctx, internalStoreSQLiteBusyDelay(attempts)); e != nil {
			return e
		}
	}
	return errConversationBusy
}

func (s *graphjinService) moveConversation(ctx context.Context, tx *sql.Tx, v conversationView, head int64, version string) error {
	_, kind, _ := s.threadDB()
	stmt := storeStatement(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, changeRoom)
	res, err := stmt.Exec(ctx, tx, head, version, v.Revision+1, time.Now().UTC(), v.ID, v.account, v.OwnerID, v.scope, v.Revision, v.Version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errConversationBusy
	}
	schema := s.conf().Core.EffectiveArtifactsConfig().Schema
	key := conversationRevisionKey(v.scope, v.ID)
	if _, err := storeStatement(kind, schema, conversationRevisionInsert).Exec(ctx, tx, key, 0); err != nil {
		return err
	}
	var now any = storeNow()
	if kind == "postgres" || kind == "" {
		now = time.Now().UTC()
	}
	_, err = storeStatement(kind, schema, revisionIncrement).Exec(ctx, tx, now, key)
	return err
}

func (s *graphjinService) addConversationMember(ctx context.Context, v conversationView, member string) error {
	return s.insertStoreRow(ctx, "conversation_members", map[string]any{
		"id": reviewKey(v.ID, member), "conversation_id": v.ID, "account_id": workAccountID(ctx),
		"owner_id": v.OwnerID, "member_id": member, "generation": taskRandomHex(), "joined_seq": v.Head, "seen_seq": v.Head,
	})
}

func (s *graphjinService) createConversation(ctx context.Context, title string, recipients []string) (conversationView, error) {
	if !s.conversationAllowed(ctx) || !s.canOpenNotificationThread(ctx) || !s.shareManagerAllowed(ctx) {
		return conversationView{}, errThreadNotFound
	}
	title = strings.TrimSpace(title)
	if !validReviewText(title, 191) || len(recipients) == 0 || len(recipients) >= conversationMaxPeople {
		return conversationView{}, errConversationInvalid
	}
	me, _ := artifactUserID(ctx)
	v := conversationView{ID: "cv_" + taskRandomHex(), Title: title, OwnerID: me, Me: me, Version: taskRandomHex()}
	err := s.conversationTransaction(ctx, func(ctx context.Context, _ *sql.Tx) error {
		ids := []string{me}
		for _, input := range recipients {
			id, viewer, err := s.documentRecipient(ctx, input, me)
			if err != nil || slices.Contains(ids, id) || !s.collaborationParticipant(ctx, viewer) {
				return errConversationInvalid
			}
			ids = append(ids, id)
		}
		if err := s.insertStoreRow(ctx, "conversations", map[string]any{
			"id": v.ID, "title": v.Title, "owner_id": me, "account_id": workAccountID(ctx), "scope_key": s.conversationScope(ctx),
			"head": 0, "access_version": v.Version,
		}); err != nil {
			return err
		}
		for _, id := range ids {
			if err := s.addConversationMember(ctx, v, id); err != nil {
				return err
			}
		}
		if !core.SourceAccessStillCurrent(ctx) {
			return errThreadNotFound
		}
		return nil
	})
	return v, err
}

func (s *graphjinService) editConversation(ctx context.Context, id, version, recipient string, remove bool) error {
	if !s.shareManagerAllowed(ctx) {
		return errThreadNotFound
	}
	return s.conversationTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		v, err := s.conversationFor(ctx, id)
		if err != nil {
			return err
		}
		if v.Me != v.OwnerID {
			return errThreadNotFound
		}
		if v.Version != version {
			return errConversationChanged
		}
		q := s.storeQuery("conversation_members", "id").Where(workOwnerScope(ctx, v.OwnerID), gql.Eq("conversation_id", v.ID))
		var member string
		if remove {
			if recipient == v.Me {
				return errConversationInvalid
			}
			member = recipient
			rows, err := s.internalStoreRows(ctx, q.Where(gql.Eq("member_id", member)).Limit(1))
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return errConversationInvalid
			}
		} else {
			var viewer context.Context
			member, viewer, err = s.documentRecipient(ctx, recipient, v.Me)
			if err != nil || !s.collaborationParticipant(ctx, viewer) {
				return errConversationInvalid
			}
			rows, err := s.internalStoreRows(ctx, q.Limit(conversationMaxPeople))
			if err != nil {
				return err
			}
			if len(rows) >= conversationMaxPeople {
				return errConversationInvalid
			}
			if slices.ContainsFunc(rows, func(row map[string]any) bool {
				return stringMapValue(row, "id") == reviewKey(v.ID, member)
			}) {
				return errConversationInvalid
			}
		}
		if err := s.moveConversation(ctx, tx, v, v.Head, taskRandomHex()); err != nil {
			return err
		}
		if remove {
			v.roster = slices.DeleteFunc(v.roster, func(b conversationBot) bool { return b.AddedBy == member })
			if err := s.saveConversationRoster(ctx, v); err != nil {
				return err
			}
			_, err = s.internalStoreRows(ctx, q.Where(gql.Eq("member_id", member)).Delete())
		} else {
			err = s.addConversationMember(ctx, v, member)
		}
		if err == nil && !core.SourceAccessStillCurrent(ctx) {
			return errConversationBusy
		}
		return err
	})
}

func (s *graphjinService) conversationPosts(ctx context.Context, v conversationView) gql.Query {
	return s.storeQuery("conversation_posts", conversationPostFields).
		Where(workOwnerScope(ctx, v.OwnerID), gql.Eq("conversation_id", v.ID))
}

func conversationPost(row map[string]any) conversationMessage {
	m := conversationMessage{
		ID: stringMapValue(row, "id"), Seq: int64MapValue(row, "seq"), AuthorID: stringMapValue(row, "author_id"),
		BotID: stringMapValue(row, "bot_id"), ClientID: stringMapValue(row, "client_id"), ReplyTo: stringMapValue(row, "reply_to"),
		RequestID: stringMapValue(row, "request_id"), Content: stringMapValue(row, "content"), CreatedAt: stringMapValue(row, "created_at"),
		evidence: stringMapValue(row, "evidence"),
	}
	_ = json.Unmarshal([]byte(stringMapValue(row, "mentions")), &m.Mentions)
	return m
}

func (s *graphjinService) insertConversationPost(ctx context.Context, v conversationView, m conversationMessage, digest string) error {
	return s.insertStoreRow(ctx, "conversation_posts", map[string]any{
		"id": m.ID, "account_id": workAccountID(ctx), "owner_id": v.OwnerID, "conversation_id": v.ID,
		"seq": m.Seq, "author_id": m.AuthorID, "bot_id": m.BotID, "client_id": m.ClientID, "send_digest": digest,
		"reply_to": m.ReplyTo, "request_id": m.RequestID, "mentions": jsonText(m.Mentions), "content": m.Content, "evidence": m.evidence,
	})
}

func (s *graphjinService) readConversation(ctx context.Context, id string, after, before int64, around string, requestAfter int64, verify ...string) (conversationView, error) {
	v, err := s.conversationFor(ctx, id)
	if err != nil {
		return conversationView{}, err
	}
	v.PrimaryBot = primaryBotID(v.account, v.Me)
	v.Bots = s.visibleConversationBots(ctx, v)
	v.Members, err = s.conversationMembers(ctx, v)
	if err != nil {
		return conversationView{}, err
	}
	if requestAfter >= 0 && (requestAfter > v.Revision || v.Revision-requestAfter > 200) {
		v.Reset = true
		after, requestAfter = -1, -1
	}
	from, through := max(after, v.joined), v.Head
	if around != "" {
		rows, err := s.internalStoreRows(ctx, s.conversationPosts(ctx, v).Where(gql.Eq("id", around), gql.Gt("seq", v.joined)).Limit(1))
		if err != nil || len(rows) != 1 {
			return conversationView{}, errThreadNotFound
		}
		target := conversationPost(rows[0])
		if target.BotID != "" && !s.canReadConversationBot(ctx, v, target) {
			return conversationView{}, errThreadNotFound
		}
		through = min(through, target.Seq+conversationPageSize/2)
	}
	if before > 0 {
		through = min(through, before-1)
	}
	if after >= 0 {
		through = min(through, from+conversationPageSize)
	} else {
		from = max(from, through-conversationPageSize)
	}
	rows, err := s.internalStoreRows(ctx, s.conversationPosts(ctx, v).Where(gql.Gt("seq", from), gql.Lte("seq", through)).
		OrderBy(gql.Asc("seq")).Limit(conversationPageSize))
	if err != nil {
		return conversationView{}, err
	}
	v.Earlier, v.More = from > v.joined, through < v.Head
	var ids []string
	for _, row := range rows {
		m := conversationPost(row)
		if m.BotID != "" && !s.canReadConversationBot(ctx, v, m) {
			m = conversationMessage{ID: m.ID, Seq: m.Seq, Content: "This reply is no longer available."}
		}
		if m.AuthorID != v.Me {
			m.ClientID = ""
		}
		ids = append(ids, m.ID)
		v.Messages = append(v.Messages, m)
	}
	if len(verify) != 0 {
		// Refresh bot statuses attached to already loaded questions even
		// when changing bot access did not advance the room revision.
		ids = append(ids, verify...)
		protected, err := s.internalStoreRows(ctx, s.conversationPosts(ctx, v).
			Where(gql.In("id", verify), gql.Gt("seq", v.joined), gql.Neq("bot_id", "")).Limit(len(verify)))
		if err != nil {
			return conversationView{}, err
		}
		for _, row := range protected {
			m := conversationPost(row)
			if !s.canReadConversationBot(ctx, v, m) {
				v.Withdrawn = append(v.Withdrawn, conversationMessage{ID: m.ID, Seq: m.Seq, Content: "This reply is no longer available."})
			}
		}
	}
	v.Requests, err = s.conversationRequestViews(ctx, v, ids, requestAfter)
	if err != nil {
		return conversationView{}, err
	}
	now, err := s.conversationFor(ctx, id)
	if err != nil || now.Version != v.Version || now.generation != v.generation || !core.SourceAccessStillCurrent(ctx) {
		return conversationView{}, errThreadNotFound
	}
	return v, nil
}

func (s *graphjinService) setConversationSeen(ctx context.Context, id string, through int64) error {
	v, err := s.conversationFor(ctx, id)
	if err != nil {
		return err
	}
	if through > v.Head || through < v.joined {
		return errConversationInvalid
	}
	_, err = s.internalStoreRows(ctx, s.storeQuery("conversation_members", "id").
		Where(workOwnerScope(ctx, v.OwnerID), gql.Eq("id", reviewKey(v.ID, v.Me)), gql.Eq("generation", v.generation), gql.Lt("seen_seq", through)).
		Update(map[string]any{"seen_seq": through}))
	return err
}

func (s *graphjinService) sendConversation(ctx context.Context, room string, c conversationSend) (conversationReceipt, error) {
	var out conversationReceipt
	if !s.shareManagerAllowed(ctx) {
		return out, fmt.Errorf("send scope: %w", errThreadNotFound)
	}
	c.Content = strings.TrimSpace(c.Content)
	if !validReviewText(c.ClientID, 128) || c.Content == "" || len(c.Content) > maxMessageBytes || strings.ContainsRune(c.Content, 0) ||
		len(c.Mentions) >= conversationMaxPeople || len(c.Bots) > 2 || (c.Replace != "" && len(c.Bots) != 0) {
		return out, errConversationInvalid
	}
	slices.Sort(c.Mentions)
	slices.Sort(c.Bots)
	c.Mentions, c.Bots = slices.Compact(c.Mentions), slices.Compact(c.Bots)
	digest := reviewKey("send", jsonText(c))
	err := s.conversationTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		out = conversationReceipt{}
		v, err := s.conversationFor(ctx, room)
		if err != nil {
			return err
		}
		id := reviewKey(v.ID, v.Me, v.generation, c.ClientID)
		existing, err := s.internalStoreRows(ctx, s.conversationPosts(ctx, v).Where(gql.Eq("id", id)).Limit(1))
		if err != nil {
			return err
		}
		if len(existing) != 0 {
			if stringMapValue(existing[0], "send_digest") != digest {
				return errConversationConflict
			}
			out.Message, out.Duplicate = conversationPost(existing[0]), true
			out.Requests, err = s.conversationRequestViews(ctx, v, []string{id}, -1)
			return err
		}
		if c.Audience != v.Version {
			return errConversationChanged
		}
		msg := conversationMessage{ID: id, Seq: v.Head + 1, AuthorID: v.Me, Content: c.Content, ClientID: c.ClientID, ReplyTo: c.ReplyTo, Mentions: c.Mentions, CreatedAt: storeNow()}
		if c.ReplyTo != "" {
			rows, err := s.internalStoreRows(ctx, s.conversationPosts(ctx, v).Where(gql.Eq("id", c.ReplyTo), gql.Gt("seq", v.joined)).Limit(1))
			if err != nil || len(rows) != 1 {
				return errConversationInvalid
			}
			parent := conversationPost(rows[0])
			if parent.BotID != "" && !s.canReadConversationBot(ctx, v, parent) {
				return errConversationInvalid
			}
		}
		if len(c.Mentions) != 0 {
			members, err := s.conversationMembers(ctx, v)
			if err != nil {
				return err
			}
			for _, id := range c.Mentions {
				if id == v.Me || !slices.ContainsFunc(members, func(m conversationMember) bool { return m.ID == id }) {
					return errConversationInvalid
				}
			}
		}
		if err := s.moveConversation(ctx, tx, v, msg.Seq, v.Version); err != nil {
			return err
		}
		bots := c.Bots
		if c.Replace != "" {
			old, err := s.conversationChangeRequest(ctx, v, c.Replace, c.ReplaceVersion, "replaced")
			if err != nil {
				return err
			}
			msg.ReplyTo = old.MessageID
			bots = []string{old.Bot}
		}
		if err := s.insertConversationPost(ctx, v, msg, digest); err != nil {
			return err
		}
		out.Message = msg
		for _, bot := range bots {
			r, err := s.queueConversationRequest(ctx, v, msg, bot)
			if err != nil {
				return err
			}
			out.Requests = append(out.Requests, r)
		}
		for _, member := range c.Mentions {
			if err := s.storeConversationMention(ctx, v, msg, member); err != nil {
				return err
			}
		}
		if !core.SourceAccessStillCurrent(ctx) {
			return errConversationBusy
		}
		return nil
	})
	if err == nil && !out.Duplicate {
		s.signalConversationWork()
		s.signalConversationRoom(s.conversationScope(ctx), room)
	}
	return out, err
}

func (s *graphjinService) storeConversationMention(ctx context.Context, v conversationView, m conversationMessage, member string) error {
	viewer := s.ownerContext(ctx, member, accountRoleUser, workAccountID(ctx))
	if !s.notificationsEnabled() || !shareScopesCurrent(ctx, viewer) || !s.nativeSystemRootAccess(viewer, notificationsRootTable, systemActionRead) {
		return nil
	}
	key := reviewKey("conversation_mention", v.ID, m.ID)
	return s.insertStoreRow(ctx, "notifications", map[string]any{
		"id": notificationID(member, v.account, key), "owner_id": member, "account_id": v.account,
		"kind": "conversation_mention", "severity": notificationSeverityInfo, "title": "A teammate mentioned you",
		"body": "Open the conversation to see the message.", "dedupe_key": key, "ref_kind": "conversation",
		"ref_id": v.ID, "link": "/user/conversations?id=" + url.QueryEscape(v.ID) + "&message=" + url.QueryEscape(m.ID), "seen": false,
	})
}
