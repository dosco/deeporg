package serv

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
	"github.com/dosco/graphjin/serv/v4/internal/storecols"
)

// A private answer is a sibling of the shared answer. Its only public
// reference is the original request, which exists for every bot question.
type conversationPrivateReply struct {
	RequestID       string                    `json:"request_id"`
	Content         string                    `json:"content"`
	Revision        int64                     `json:"revision,string"`
	History         []conversationPrivateTurn `json:"history,omitempty"`
	proof           conversationProof
	bot, generation string
}

func (s *graphjinService) storePrivateConversationReply(ctx context.Context, j conversationJob, a conversationAnswer) error {
	if err := s.insertStoreRow(ctx, "conversation_private_replies", map[string]any{
		"id": j.ID, "owner_id": j.owner, "account_id": j.account, "scope_key": j.scope,
		"conversation_id": j.room, "generation": j.generation, "bot_id": j.Bot,
		"content": a.text, "evidence": jsonText(a.proof),
	}); err != nil {
		return err
	}
	if !s.notificationsEnabled() || !s.nativeSystemRootAccess(ctx, notificationsRootTable, systemActionRead) {
		return nil
	}
	key := reviewKey("private_conversation_reply", j.ID)
	return s.insertStoreRow(ctx, "notifications", map[string]any{
		"id": notificationID(j.owner, j.account, key), "owner_id": j.owner, "account_id": j.account,
		"kind": "conversation_reply", "severity": notificationSeverityInfo, "title": "A bot replied privately",
		"body": "Open the conversation to read your reply.", "dedupe_key": key, "ref_kind": "conversation",
		"ref_id": j.room, "link": "/user/conversations?id=" + url.QueryEscape(j.room) + "&message=" + url.QueryEscape(j.MessageID), "seen": false,
	})
}

// Return a complete replacement for the requested IDs, including on an
// incremental refresh. Missing, withdrawn and somebody else's replies look
// identical. Only the current membership and join generation may open them.
func (s *graphjinService) privateConversationReplies(ctx context.Context, room string, ids []string, open string) ([]conversationPrivateReply, error) {
	if len(ids) == 0 || len(ids) > 80 {
		return nil, errConversationInvalid
	}
	for _, id := range ids {
		if !validReviewText(id, 128) {
			return nil, errConversationInvalid
		}
	}
	v, err := s.conversationFor(ctx, room)
	if err != nil {
		return nil, err
	}
	fields := "id bot_id content evidence revision"
	if open != "" {
		if len(ids) != 1 || ids[0] != open {
			return nil, errConversationInvalid
		}
		fields += " history"
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("conversation_private_replies", fields).
		Where(workOwnerScope(ctx, v.Me), gql.Eq("scope_key", v.scope), gql.Eq("conversation_id", v.ID),
			gql.Eq("generation", v.generation), gql.In("id", ids)).Limit(len(ids)))
	if err != nil {
		return nil, err
	}
	access := s.collaborationAccess(ctx, ctx, false)
	replies := []conversationPrivateReply{}
	stamps := make(map[string]string)
	for _, row := range rows {
		bot := stringMapValue(row, "bot_id")
		stamp, ok := stamps[bot]
		if !ok {
			_, stamp = s.conversationProfile(ctx, bot, v.Me)
			stamps[bot] = stamp
		}
		var proof conversationProof
		if json.Unmarshal([]byte(stringMapValue(row, "evidence")), &proof) != nil || proof.Labels != nil ||
			proof.Config != s.conf().storeVersion || stamp == "" || proof.BotStamp != stamp ||
			!proof.matches(ctx, v.Me) || !access.allowsBot(proof.Reads) {
			continue
		}
		reply := conversationPrivateReply{RequestID: stringMapValue(row, "id"), Content: stringMapValue(row, "content"),
			Revision: int64MapValue(row, "revision"), proof: proof, bot: bot, generation: v.generation}
		if open != "" && reply.Revision > 1 {
			if json.Unmarshal([]byte(stringMapValue(row, "history")), &reply.History) != nil || int64(len(reply.History)) != reply.Revision-1 {
				continue
			}
		}
		replies = append(replies, reply)
	}
	now, err := s.conversationFor(ctx, room)
	if err != nil || now.generation != v.generation || now.Version != v.Version || !core.SourceAccessStillCurrent(ctx) {
		return nil, errThreadNotFound
	}
	return replies, nil
}

type conversationPrivateTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}
type conversationPrivateAsk struct {
	RequestID string `json:"request_id"`
	Revision  int64  `json:"revision,string"`
	Question  string `json:"question"`
}

var (
	errPrivateConflict = errors.New("This private discussion changed. Review the latest reply and try again.")
	errPrivateAnswer   = errors.New("The bot could not verify a private answer. Try a more specific question.")
	privateCols        = storecols.ConversationPrivateReplies
	appendPrivateTurn  = mustStoreDocument(gql.From(privateCols).
				Where(privateCols.ID.EqParam("v4"), privateCols.Revision.EqParam("v5"), privateCols.AccountID.EqParam("v6"),
			privateCols.OwnerID.EqParam("v7"), privateCols.ScopeKey.EqParam("v8"), privateCols.ConversationID.EqParam("v9"),
			privateCols.Generation.EqParam("v10")).
		Update(storeBindings(privateCols.Revision, privateCols.History, privateCols.Evidence)).Returning("affected_rows"))
)

// This is a private, bounded follow-up to an existing answer. Never accept
// history, a bot identity, membership or evidence from the browser. There is
// no shared post, request status change, notification or room revision.
func (s *graphjinService) askPrivateConversation(ctx context.Context, room string, ask conversationPrivateAsk) (conversationPrivateReply, error) {
	var empty conversationPrivateReply
	if !s.shareManagerAllowed(ctx) {
		return empty, errThreadNotFound
	}
	ask.Question = strings.TrimSpace(ask.Question)
	if ask.Question == "" || len(ask.Question) > 16<<10 || strings.ContainsRune(ask.Question, 0) || ask.Revision < 1 || ask.Revision > 12 {
		return empty, errConversationInvalid
	}
	replies, err := s.privateConversationReplies(ctx, room, []string{ask.RequestID}, ask.RequestID)
	if err != nil || len(replies) != 1 {
		return empty, errThreadNotFound
	}
	reply := replies[0]
	if reply.Revision != ask.Revision {
		return empty, errPrivateConflict
	}
	v, err := s.conversationFor(ctx, room)
	if err != nil || v.generation != reply.generation {
		return empty, errThreadNotFound
	}
	rows, err := s.internalStoreRows(ctx, s.conversationRequests(v).Where(gql.Eq("id", ask.RequestID), gql.Eq("owner_id", v.Me), gql.Eq("generation", v.generation)).Limit(1))
	if err != nil || len(rows) != 1 {
		return empty, errThreadNotFound
	}
	j := conversationJobFrom(rows[0])
	p, stamp := s.conversationProfile(ctx, j.Bot, j.owner)
	if !v.activeBot(j.Bot) || p == nil || j.Bot != reply.bot || stamp != reply.proof.BotStamp || stamp != j.input.BotStamp {
		return empty, errThreadNotFound
	}
	rows, err = s.internalStoreRows(ctx, s.conversationPosts(ctx, v).Where(gql.Eq("id", j.MessageID), gql.Eq("author_id", v.Me), gql.Gt("seq", v.joined)).Limit(1))
	if err != nil || len(rows) != 1 {
		return empty, errThreadNotFound
	}
	one, ok := s.conversationReaders(ctx, v, []conversationMember{{ID: v.Me}}, j)
	if !ok {
		return empty, errThreadNotFound
	}
	history := []conversationPrivateTurn{{Question: stringMapValue(rows[0], "content"), Answer: reply.Content}}
	history = append(history, reply.History...)
	// The original and the latest two exchanges are enough to resolve
	// follow-ups. Keep the full dependency set even for omitted turns.
	if len(history) > 3 {
		history = append(history[:1], history[len(history)-2:]...)
	}
	j.ID = reviewKey(j.ID, "followup", taskRandomHex())
	execution, cancel := context.WithTimeout(ctx, 80*time.Second)
	defer cancel()
	answer, proof := s.runConversationRead(execution, j, ask.Question, p, one, history)
	if answer == "" || !s.conversationProofAllowed(ctx, j, one, proof, true) {
		return empty, errPrivateAnswer
	}
	var all shareRequirements
	for _, read := range append(reply.proof.Reads, proof.Reads...) {
		if all.add(read) != nil {
			return empty, errPrivateAnswer
		}
	}
	proof.Reads = all.fragments
	reply.History = append(reply.History, conversationPrivateTurn{Question: ask.Question, Answer: answer})
	reply.Revision++
	err = s.conversationTransaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		now, err := s.conversationFor(ctx, room)
		if err != nil || now.Version != v.Version || !now.activeBot(j.Bot) || now.generation != reply.generation || now.Me != j.owner {
			return errThreadNotFound
		}
		readers, ok := s.conversationReaders(ctx, now, []conversationMember{{ID: v.Me}}, j)
		if !ok || !s.conversationProofAllowed(ctx, j, readers, proof, false) {
			return errThreadNotFound
		}
		_, kind, _ := s.threadDB()
		stmt := storeStatement(kind, s.conf().Core.EffectiveArtifactsConfig().Schema, appendPrivateTurn)
		err = stmt.ExecRevision(ctx, tx, reply.Revision, jsonText(reply.History), jsonText(proof), ask.RequestID, ask.Revision, v.account, v.Me, v.scope, room, v.generation)
		return storeRevisionError(err, errPrivateConflict)
	})
	if err != nil {
		return empty, err
	}
	return reply, nil
}
