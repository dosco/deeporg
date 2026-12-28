package serv

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

const liveLoadWindow = "load-model"

func liveLoadConfig(t *testing.T) gjagent.Config {
	t.Helper()
	cfg := gjagent.Config{
		Provider: os.Getenv("GJ_AGENT_PROVIDER"), Model: os.Getenv("GJ_AGENT_MODEL"),
		APIKeyEnv: os.Getenv("GJ_AGENT_API_KEY_ENV"), TimeoutSeconds: 120,
		WriteApproval: gjagent.WriteApprovalOff,
	}
	if cfg.Provider == "" || cfg.Model == "" || cfg.APIKeyEnv == "" || !cfg.APIKeyConfigured() {
		t.Fatal("set GJ_AGENT_PROVIDER, GJ_AGENT_MODEL, GJ_AGENT_API_KEY_ENV and the referenced key")
	}
	return cfg
}

// Both the planning and the data agents use the actual configured provider.
// Independent labels let the parent verify both writes even if the clients
// disconnect and the replicas lose all of their Redis keys.
func TestChatRedisRecoveryLive(t *testing.T) {
	if os.Getenv("GJ_TEST_CHAT_LIVE") != "1" {
		t.Skip("set GJ_TEST_CHAT_LIVE=1 to make billable model calls")
	}
	c := liveLoadConfig(t)
	count := 8
	if v := os.Getenv("GJ_TEST_CHAT_LIVE_COUNT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 4 || n > 32 {
			t.Fatal("GJ_TEST_CHAT_LIVE_COUNT must be 4..32")
		}
		count = n
	}
	t.Logf("lead and workers: %s/%s", c.Provider, c.Model)
	runChatRecoveryLoad(t, liveLoadWindow, count)
}

func liveOrderPrompt(label string) string {
	return fmt.Sprintf("Create two separate sales orders now. Send exactly two independent instructions in parallel, one to each of two different data agents. Do not combine them. First agent: insert one row into sales_orders in salesdb with order_ref 61%s. Second agent: insert one row into sales_orders in salesdb with order_ref 82%s. Leave id to the database in both cases. Each agent should return the inserted id and order_ref. Report both references and their generated IDs.", label, label)
}

// The third victim must own an unfinished chat with a worker result already
// in the installation store. A new worker execution gets a new trace ID.
type liveWorkerProof struct{ run, token, trace string }

func completedLiveWorkers(t *testing.T, d crashDatabases, db *sql.DB, admitted map[string]string) map[string]liveWorkerProof {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), d.query(`SELECT r.id,r.replica,w.data FROM {runs} r JOIN {auth_sessions} w ON w.lookup_key=r.id
		WHERE r.status='running' AND w.kind=? AND w.state_key='done' ORDER BY r.id,w.id`), chatWorkerKind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	ready := map[string]liveWorkerProof{}
	for rows.Next() {
		var p liveWorkerProof
		var data []byte
		if err := rows.Scan(&p.run, &p.token, &data); err != nil {
			t.Fatal(err)
		}
		var w workerResult
		if err := decodeWorker(data, &w); err != nil {
			t.Fatal(err)
		}
		if w.Response.Status == gjagent.StatusAnswered && w.Response.TraceID != "" {
			p.trace = w.Response.TraceID
			ready[admitted[p.run]] = p
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ready
}

func logLiveChatResults(t *testing.T, d crashDatabases, db *sql.DB) {
	rows, err := db.Query(d.query("SELECT run_id,payload FROM {run_events} WHERE kind='result'"))
	if err != nil {
		t.Log(err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		var r gjagent.Response
		if rows.Scan(&id, &raw) != nil || json.Unmarshal(raw, &r) != nil {
			continue
		}
		t.Logf("%s %s: %.300s %.600s %.1200s", id, r.Status, r.Answer, jsonText(r.Errors), jsonText(r.Data))
		// Keep the tool trail even when a provider reports a refusal without
		// structured errors. The temporary databases disappear after the test.
		var events struct{ Actions []gjagent.ActionEvent }
		if json.Unmarshal(raw, &events) == nil {
			for _, a := range events.Actions {
				t.Logf("%s worker %d: %s %s %s %.300s %.300s", id, a.Delegate, a.Source, a.Tool, a.Status, jsonText(a.Args), a.Error)
			}
		}
	}
}

func checkLiveChatResults(t *testing.T, d crashDatabases, db, sales *sql.DB, cases map[string]string, prior liveWorkerProof) {
	t.Helper()
	orders := map[string]int{}
	rows, err := sales.Query("SELECT id,order_ref FROM sales_orders")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var ref string
		if err := rows.Scan(&id, &ref); err != nil {
			t.Fatal(err)
		}
		if first, ok := orders[ref]; ok {
			t.Errorf("duplicate order %s in rows %d and %d", ref, first, id)
		}
		orders[ref] = id
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var total int
	traces := map[string]string{}
	for id, label := range cases {
		var raw []byte
		var calls, in, out int
		var token string
		if err := db.QueryRow(d.query(`SELECT r.replica,r.llm_calls,r.tokens_in,r.tokens_out,e.payload FROM {runs} r
			JOIN {run_events} e ON e.run_id=r.id WHERE r.id=? AND e.kind='result'`), id).Scan(&token, &calls, &in, &out, &raw); err != nil {
			t.Fatal(err)
		}
		if calls < 3 || in <= 0 || out <= 0 {
			t.Errorf("%s: missing model usage: %d calls %d/%d tokens", id, calls, in, out)
		}
		total += calls
		if id == prior.run && token == prior.token {
			t.Errorf("%s did not change owners", id)
		}
		var reply struct {
			Status, Answer string
			Data           struct {
				Delegations []struct{ Question, Status string }
			}
			Evidence struct {
				Delegations []struct {
					TraceID string `json:"trace_id"`
				}
			}
			Actions []gjagent.ActionEvent
		}
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.Status != gjagent.StatusAnswered || len(reply.Data.Delegations) != 2 || len(reply.Evidence.Delegations) != 2 {
			t.Errorf("%s: expected two workers and an answer", id)
		}
		for _, w := range reply.Evidence.Delegations {
			if w.TraceID == "" || traces[w.TraceID] != "" {
				t.Errorf("%s: missing or repeated worker trace %q", id, w.TraceID)
			}
			traces[w.TraceID] = id
		}
		writes := map[int]int{}
		for _, a := range reply.Actions {
			if a.Source == "model" && a.Tool == "execute_graphql" && a.Status == "ok" && gjagent.ContainsMutationOperation(stringArg(a.Args, "query")) {
				writes[a.Delegate]++
			}
		}
		if len(writes) != 2 || writes[1] != 1 || writes[2] != 1 {
			t.Errorf("%s: expected one successful mutation by each worker, got %v", id, writes)
		}
		for _, prefix := range []string{"61", "82"} {
			ref := prefix + label
			if _, ok := orders[ref]; !ok {
				t.Errorf("%s: missing order %s", id, ref)
			}
			delete(orders, ref)
			n := 0
			for _, r := range reply.Data.Delegations {
				if r.Status == gjagent.StatusAnswered && strings.Contains(strings.ReplaceAll(r.Question, ",", ""), ref) {
					n++
				}
			}
			if n != 1 || !strings.Contains(strings.ReplaceAll(reply.Answer, ",", ""), ref) {
				t.Errorf("%s: %d successful workers for %s, reply: %s", id, n, ref, reply.Answer)
			}
		}
	}
	if len(orders) != 0 {
		t.Errorf("unexpected orders %v", orders)
	}
	t.Logf("%d recorded model calls, %d worker traces", total, len(traces))
	if traces[prior.trace] != prior.run {
		t.Errorf("%s: did not reuse completed worker %q", prior.run, prior.trace)
	} else {
		t.Logf("%s reused pre-kill worker %s", prior.run, prior.trace)
	}
}
