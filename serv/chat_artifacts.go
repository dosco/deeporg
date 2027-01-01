package serv

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

// A private chat artifact belongs to an assistant message. The address only
// locates that message. Each artifact still checks its own authority.
type chatArtifactOrigin struct {
	Thread  string `json:"thread"`
	Message string `json:"message"`
	Seq     int64  `json:"seq"`
}

func (o chatArtifactOrigin) url() string {
	return chatArtifactURL(o.Thread, o.Seq)
}

func chatArtifactURL(thread string, seq int64) string {
	return "/user/agent?" + url.Values{
		"thread": {thread}, "message_seq": {strconv.FormatInt(seq, 10)},
	}.Encode()
}

func (s *graphjinService) canReadChatArtifactThread(ctx context.Context, thread string) bool {
	owner, ok := artifactUserID(ctx)
	if !ok || isAgentCaller(ctx) || !s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionRead) ||
		!s.nativeSystemRootAccess(ctx, threadMessagesRootTable, systemActionRead) {
		return false
	}
	row, err := s.ownedThreadStoreRow(ctx, thread)
	return err == nil && matchesThreadOwner(row, owner, workAccountID(ctx)) && !threadHasSource(row) && stringMapValue(row, "channel") == "web"
}

func chatArtifactMessageScope(ctx context.Context, thread string) gql.Predicate {
	owner, _ := artifactUserID(ctx)
	return gql.And(workOwnerScope(ctx, owner), visibleLabelRows(ctx), gql.Eq("thread_id", thread), gql.Eq("role", "assistant"))
}

func (s *graphjinService) readChatArtifactMessage(ctx context.Context, thread, message string) (chatArtifactOrigin, gjagent.Response, error) {
	var origin chatArtifactOrigin
	var response gjagent.Response
	if thread == "" || message == "" || !s.canReadChatArtifactThread(ctx, thread) {
		return origin, response, errThreadNotFound
	}
	rows, err := s.internalStoreRows(ctx, s.storeQuery("messages", messageStoreFields).Where(
		chatArtifactMessageScope(ctx, thread), gql.Eq("id", message),
	))
	if err != nil || len(rows) != 1 || json.Unmarshal([]byte(jsonMapString(rows[0], "response_json")), &response) != nil {
		return origin, response, errThreadNotFound
	}
	return chatArtifactOrigin{Thread: thread, Message: message, Seq: int64MapValue(rows[0], "seq")}, response, nil
}
