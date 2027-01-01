package serv

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
)

func threadGraphQL(t *testing.T, svc *graphjinService, ctx context.Context, query string) (map[string]json.RawMessage, string) {
	t.Helper()
	res, err := svc.gj().GraphQL(svc.applyIdentityContext(ctx), query, nil, &core.RequestConfig{})
	if err != nil {
		return nil, err.Error()
	}
	if len(res.Errors) != 0 {
		return nil, catalogGraphQLErrors(res.Errors)
	}
	var out map[string]json.RawMessage
	_ = json.Unmarshal(res.Data, &out)
	return out, ""
}

func threadRows(t *testing.T, raw json.RawMessage) []map[string]any {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("decode rows %s: %v", raw, err)
	}
	return rows
}

// Threads, messages and runs are owner-scoped GraphQL roots: a GUI creates,
// renames, marks read and deletes threads, and reads their messages and runs,
// with no thread REST endpoints.
func TestThreadsAreGraphQLRoots(t *testing.T) {
	svc := newSQLiteThreadService(t)
	alice := threadUserCtx("alice")
	bob := threadUserCtx("bob")
	admin := contextWithUserRole(artifactUserCtx("root"), "admin")

	out, errText := threadGraphQL(t, svc, alice, `mutation { gj_thread(insert: { title: "Churn review" }) { id title unread } }`)
	if errText != "" {
		t.Fatalf("create thread: %s", errText)
	}
	var created map[string]any
	_ = json.Unmarshal(out["gj_thread"], &created)
	id, _ := created["id"].(string)
	if id == "" || created["title"] != "Churn review" {
		t.Fatalf("created thread = %s", out["gj_thread"])
	}
	thread, err := svc.ownedThreadStoreRow(alice, id)
	if err != nil {
		t.Fatal(err)
	}
	for i, content := range []string{"how many accounts churned?", "3 accounts churned."} {
		role := "user"
		if i == 1 {
			role = "assistant"
		}
		if _, err := svc.appendMessage(alice, messageSpec{ThreadID: id, Role: role, Content: content, Status: "answered",
			AccountID: stringMapValue(thread, "account_id"), OwnerID: stringMapValue(thread, "owner_id")}); err != nil {
			t.Fatal(err)
		}
	}

	if _, errText := threadGraphQL(t, svc, alice, `mutation { gj_thread(where: { id: { eq: "`+id+`" } }, update: { title: "Churn, Q3" }) { id title } }`); errText != "" {
		t.Fatalf("rename: %s", errText)
	}
	out, _ = threadGraphQL(t, svc, alice, `query { gj_thread(where: { id: { eq: "`+id+`" } }) { id title unread } }`)
	rows := threadRows(t, out["gj_thread"])
	if len(rows) != 1 || rows[0]["title"] != "Churn, Q3" || rows[0]["unread"] != true {
		t.Fatalf("thread after rename = %v, want renamed and unread", rows)
	}
	if _, errText := threadGraphQL(t, svc, alice, `mutation { gj_thread(where: { id: { eq: "`+id+`" } }, update: { last_seen_at: "now" }) { id unread } }`); errText != "" {
		t.Fatalf("mark read: %s", errText)
	}
	out, _ = threadGraphQL(t, svc, alice, `query { gj_thread { id unread } }`)
	if rows := threadRows(t, out["gj_thread"]); len(rows) != 1 || rows[0]["unread"] != false {
		t.Fatalf("thread after mark read = %v", rows)
	}

	out, _ = threadGraphQL(t, svc, alice, `query { gj_thread_message(where: { thread_id: { eq: "`+id+`" } }, order_by: { seq: asc }) { seq role content } }`)
	messages := threadRows(t, out["gj_thread_message"])
	if len(messages) != 2 || messages[1]["content"] != "3 accounts churned." {
		t.Fatalf("messages = %v", messages)
	}

	nextPage := `query { gj_thread_message(where: { thread_id: { eq: "` + id + `" }, seq: { gt: 1 } }, order_by: { seq: asc }, limit: 51) { seq content } }`
	out, errText = threadGraphQL(t, svc, alice, nextPage)
	if errText != "" {
		t.Fatalf("page forwards: %s", errText)
	}
	if page := threadRows(t, out["gj_thread_message"]); len(page) != 1 || page[0]["seq"] != float64(2) {
		t.Fatalf("forward page = %v", page)
	}
	out, errText = threadGraphQL(t, svc, bob, nextPage)
	if errText != "" || len(threadRows(t, out["gj_thread_message"])) != 0 {
		t.Fatalf("bob's forward page = %s (%s)", out, errText)
	}

	for _, ctx := range []context.Context{bob} {
		out, _ = threadGraphQL(t, svc, ctx, `query { gj_thread { id } gj_thread_message { id } }`)
		if len(threadRows(t, out["gj_thread"])) != 0 || len(threadRows(t, out["gj_thread_message"])) != 0 {
			t.Fatalf("bob sees alice's conversation: %s", out)
		}
	}
	out, _ = threadGraphQL(t, svc, admin, `query { gj_thread { id } }`)
	if len(threadRows(t, out["gj_thread"])) != 1 {
		t.Fatalf("admin threads = %s, want alice's", out["gj_thread"])
	}

	if _, errText := threadGraphQL(t, svc, alice, `mutation { gj_thread_message(where: { thread_id: { eq: "`+id+`" } }, update: { content: "rewritten" }) { id } }`); errText == "" {
		t.Fatal("a message was rewritten through GraphQL")
	}
	if _, errText := threadGraphQL(t, svc, bob, `mutation { gj_thread(where: { id: { eq: "`+id+`" } }, delete: true) { id } }`); errText == "" {
		t.Fatal("bob deleted alice's thread")
	}
	if _, errText := threadGraphQL(t, svc, alice, `mutation { gj_thread(where: { id: { eq: "`+id+`" } }, delete: true) { id deleted } }`); errText != "" {
		t.Fatalf("delete: %s", errText)
	}
	out, _ = threadGraphQL(t, svc, alice, `query { gj_thread { id } gj_thread_message { id } }`)
	if len(threadRows(t, out["gj_thread"])) != 0 || len(threadRows(t, out["gj_thread_message"])) != 0 {
		t.Fatalf("a deleted thread left rows: %s", out)
	}
	if !strings.HasPrefix(id, "th_") {
		t.Fatalf("thread id %q", id)
	}
}

func TestPrimaryHomeThreadPersistsSpeakers(t *testing.T) {
	svc := newSQLiteThreadService(t)
	alice := profileUserCtx("alice", "account_1")
	for range 3 {
		if _, err := svc.createThread(alice, threadSpec{}); err != nil {
			t.Fatal(err)
		}
	}
	home, err := svc.profileHomeThread(alice, "default")
	if err != nil {
		t.Fatalf("open Home after reaching the separate-chat quota: %v", err)
	}
	id := stringMapValue(home, "id")
	same, err := svc.profileHomeThread(alice, "default")
	if err != nil || same["id"] != id || same["is_home"] != true {
		t.Fatalf("reopen Home: %v %v", same, err)
	}
	other, err := svc.profileHomeThread(profileUserCtx("alice", "account_2"), "default")
	if err != nil || other["id"] == id {
		t.Fatalf("Home for the other account: %v %v", other, err)
	}
	if _, err := svc.updateThread(alice, id, map[string]any{"status": "archived"}); err == nil {
		t.Fatal("Home was archived")
	}
	if err := svc.deleteThread(alice, id); err == nil {
		t.Fatal("Home was deleted")
	}

	bot := addProfile(t, newArtifactControlPlane(svc), alice, "Finance", "Check order totals.")
	botID := stringMapValue(bot, "id")
	hs := &HttpService{}
	hs.Store(svc)
	withScriptedAgentRunner(t, &scriptedAgentRunner{
		resp: gjagent.Response{Status: "answered", Answer: "There were two orders."},
	})
	for _, botField := range []string{`,"bot_id":"` + botID + `"`, ""} {
		rec := postThreadTurn(t, hs, alice, `{"thread_id":"`+id+`","instruction":"How many orders?"`+botField+`}`, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("Home turn: %d %s", rec.Code, rec.Body)
		}
	}
	out, errText := threadGraphQL(t, svc, alice, `query {
		gj_thread(where: { id: { eq: "`+id+`" } }) { is_home profile }
		gj_thread_message(where: { thread_id: { eq: "`+id+`" }, role: { eq: "assistant" } }, order_by: { seq: asc }) { speaker_id }
	}`)
	if errText != "" {
		t.Fatal(errText)
	}
	if rows := threadRows(t, out["gj_thread"]); len(rows) != 1 || rows[0]["is_home"] != true || rows[0]["profile"] != "" {
		t.Fatalf("mention changed the Home bot: %v", rows)
	}
	rows := threadRows(t, out["gj_thread_message"])
	if len(rows) != 2 || rows[0]["speaker_id"] != botID || !strings.HasPrefix(stringMapValue(rows[1], "speaker_id"), "primary_") {
		t.Fatalf("stored assistant speakers: %v", rows)
	}
}
