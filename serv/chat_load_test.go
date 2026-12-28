package serv

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/serv/v4/internal/testredis"
)

// Script the two lead decisions from the request, not a shared call counter.
// On takeover an earlier model response can already be checkpointed.
type loadChatModel struct{ leadModelClient }

func (m *loadChatModel) Chat(_ context.Context, req, _ map[string]ax.Value) (ax.Value, error) {
	raw, _ := json.Marshal(req["chat_prompt"])
	if strings.Contains(string(raw), "javascriptCode") {
		return leadCode(`const r=await ask_graphjin({questions:["Book one order"]}); final("delegated")`), nil
	}
	return leadAnswers("Booked one order."), nil
}

type loadDestination struct{ gjagent.GraphRuntime }

func (d loadDestination) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	out, err := d.GraphRuntime.ExecuteGraphQL(ctx, args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "order %s: %v\n", runThreadFrom(ctx).runID, err)
	}
	return out, err
}

type loadChatWorker struct{ runtime *serviceAgentRuntime }

func (w loadChatWorker) Run(ctx context.Context, _ gjagent.Request) (gjagent.Response, error) {
	id := runThreadFrom(ctx).runID
	if !strings.HasPrefix(id, chatRunPrefix) {
		return gjagent.Response{}, fmt.Errorf("missing chat run")
	}
	// Simulate a slow model so the queue backs up even on fast machines.
	select {
	case <-ctx.Done():
		return gjagent.Response{}, ctx.Err()
	case <-time.After(600 * time.Millisecond):
	}
	result, err := w.runtime.ExecuteGraphQL(ctx, map[string]any{"query": fmt.Sprintf(`mutation { sales_orders(insert:{status:%q}) { id status } }`, id)})
	if err != nil {
		return gjagent.Response{}, err
	}
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), id) {
		return gjagent.Response{}, fmt.Errorf("order result: %.300s", raw)
	}
	return gjagent.Response{Status: "answered", Answer: "Booked one order."}, nil
}

func serveChatLoad(t *testing.T, s *graphjinService, f crashFixture) {
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return &loadChatModel{}, nil }
	newGraphJinAgentRunner = func(s *graphjinService, c gjagent.Config, _ ...gjagent.Option) (graphjinAgentRunner, error) {
		base, err := gjagent.NewCoreRuntime(s.gj(), c)
		if err != nil {
			return nil, err
		}
		return loadChatWorker{&serviceAgentRuntime{s, loadDestination{base}, c}}, nil
	}
	hs := &HttpService{}
	hs.Store(s)
	s.startThreadSweeper(t.Context())
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		owner := s.ownerContext(r.Context(), "sales", "analyst", "")
		thread, err := s.createThread(owner, threadSpec{})
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		body := fmt.Sprintf(`{"instruction":"Book one order","thread_id":%q}`, stringMapValue(thread, "id"))
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		hs.Agent(nil).ServeHTTP(w, r.WithContext(owner))
	}))
	defer endpoint.Close()
	f.mark("ready-"+f.replica, endpoint.URL+routeAgent)
	select {}
}

// Disconnect on the durable run event. The parent never resubmits a request.
func submitLoadChat(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	scan := bufio.NewScanner(res.Body)
	var event string
	for scan.Scan() {
		line := scan.Text()
		if strings.HasPrefix(line, "data: ") {
			var run struct {
				ID string `json:"run_id"`
			}
			if json.Unmarshal([]byte(line[6:]), &run) == nil && strings.HasPrefix(run.ID, chatRunPrefix) {
				return run.ID, nil
			}
		}
		event = line
	}
	return "", fmt.Errorf("admission %d: %.500s (%v)", res.StatusCode, event, scan.Err())
}

func TestChatRedisRecoveryLoad(t *testing.T) {
	count, seed := 32, time.Now().UnixNano()
	if v := os.Getenv("GJ_TEST_CHAT_LOAD"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 32 || n > 500 {
			t.Fatal("GJ_TEST_CHAT_LOAD must be 32..500")
		}
		count = n
	}
	if v := os.Getenv("GJ_TEST_CHAT_SEED"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		seed = n
	}
	rng := rand.New(rand.NewSource(seed))
	t.Logf("GJ_TEST_CHAT_SEED=%d GJ_TEST_CHAT_LOAD=%d", seed, count)
	server := startTestStoreServer(t)
	rc := testredis.StartRestartableTCP(t, os.Getenv("GJ_TEST_CHAT_DB") != "")
	dir := t.TempDir()
	d := server.databases(dir, "load")
	db, sales := d.provision(t, "load")
	logPath := filepath.Join(dir, "load.log")
	t.Cleanup(func() {
		raw, _ := os.ReadFile(logPath)
		if i := strings.Index(string(raw), "WARNING: DATA RACE"); i >= 0 {
			t.Errorf("replica data race: %.4000s", raw[i:])
		}
		if t.Failed() {
			var filtered []string
			for _, line := range strings.Split(string(raw), "\n") {
				if !strings.HasPrefix(line, "redis:") {
					filtered = append(filtered, line)
				}
			}
			t.Logf("replica logs: %.3800s", strings.Join(filtered, "\n"))
		}
	})
	type node struct {
		name, url string
		cmd       *exec.Cmd
	}
	var nodes []node
	for i := range 6 {
		name := strconv.Itoa(i)
		cmd := startChatReplica(t, server, rc.Client, dir, logPath, "load", name, 2)
		item, err := rc.BLPop(t.Context(), 30*time.Second, "test:ready-"+name).Result()
		if err != nil {
			t.Fatal(err)
		}
		nodes = append(nodes, node{name, item[1], cmd})
	}
	start := time.Now()
	accepted := make(map[string]string)
	submit := func(n int) {
		t.Helper()
		type reply struct {
			id, node string
			err      error
		}
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		replies := make(chan reply, n)
		for i := range n {
			dest := nodes[i%len(nodes)]
			go func() {
				id, err := submitLoadChat(ctx, dest.url)
				replies <- reply{id, dest.name, err}
			}()
		}
		for range n {
			r := <-replies
			if r.err != nil {
				t.Fatalf("replica %s: %v", r.node, r.err)
			}
			if _, ok := accepted[r.id]; ok {
				t.Fatalf("duplicate admission %s", r.id)
			}
			accepted[r.id] = r.node
		}
	}
	scalar := func(db *sql.DB, query string) int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), d.query(query)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	wait := func(what string, timeout time.Duration, ready func() bool) {
		t.Helper()
		end := time.Now().Add(timeout)
		for !ready() {
			if time.Now().After(end) {
				t.Fatalf("timeout awaiting %s, orders=%d done=%d", what, scalar(sales, "SELECT count(*) FROM sales_orders"), scalar(db, "SELECT count(*) FROM {runs} WHERE status='done'"))
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	// Victims are chosen only after acknowledgements. Every process both
	// serves chats and consumes work for the other replicas.
	kill := func() {
		time.Sleep(time.Duration(rng.Intn(250)) * time.Millisecond)
		i := rng.Intn(len(nodes))
		n := nodes[i]
		killChatReplica(t, n.cmd)
		nodes = append(nodes[:i], nodes[i+1:]...)
		t.Logf("SIGKILL replica %s with %d accepted", n.name, len(accepted))
	}
	submit(count * 3 / 4)
	wait("in-flight writes", 30*time.Second, func() bool { return scalar(sales, "SELECT count(*) FROM sales_orders") > 0 })
	kill()
	inflight := scalar(db, "SELECT count(*) FROM {runs} WHERE status='running'")
	if inflight == 0 {
		t.Fatal("no in-flight chats at Redis restart")
	}
	if err := rc.Set(t.Context(), "test:cold", "canary", 0).Err(); err != nil {
		t.Fatal(err)
	}
	queued, err := rc.ZCard(t.Context(), "deeporg:tq:{crash}:due:delegates").Result()
	if err != nil || queued == 0 {
		t.Fatalf("expected outstanding delegates: %d %v", queued, err)
	}
	t.Logf("cold restart with %d unfinished chats and %d outstanding delegates", inflight, queued)
	rc.Kill(t)
	kill()
	submit(count - len(accepted))
	time.Sleep(1500 * time.Millisecond)
	rc.Start(t)
	if n, err := rc.Exists(t.Context(), "test:cold").Result(); err != nil || n != 0 {
		t.Fatalf("expected cold restart: %d %v", n, err)
	}
	t.Logf("Redis restarted empty, %d accepted", len(accepted))
	kill()
	wait("all chat completions", 3*time.Minute, func() bool {
		var id, status, reason string
		err := db.QueryRow(d.query("SELECT id,status,error FROM {runs} WHERE status NOT IN ('done','running') LIMIT 1")).Scan(&id, &status, &reason)
		if err != sql.ErrNoRows {
			t.Fatalf("chat %q status %s: %s (%v)", id, status, reason, err)
		}
		return scalar(db, "SELECT count(*) FROM {runs} WHERE status='done'") == count
	})
	wait("receipt cleanup", 45*time.Second, func() bool {
		return scalar(db, "SELECT count(*) FROM {chat_receipt_cleanup}") == 0 && scalar(sales, "SELECT count(*) FROM {chat_receipts}") == 0
	})
	// The business table deliberately has no unique constraint on status.
	// Matching totals alone would miss a duplicate that masks a lost job.
	for _, check := range []struct {
		db    *sql.DB
		query string
	}{
		{db, "SELECT id FROM {runs} WHERE status='done'"},
		{db, "SELECT run_id FROM {messages} WHERE role='assistant' AND content='Booked one order.'"},
		{db, "SELECT run_id FROM {run_events} WHERE kind='complete'"},
		{db, "SELECT r.id FROM {runs} r JOIN {agent_usage} u ON u.ref=r.thread_id"},
		{sales, "SELECT status FROM sales_orders"},
	} {
		rows, err := check.db.Query(d.query(check.query))
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			if _, ok := accepted[id]; !ok || seen[id] {
				t.Errorf("%s: duplicate or unknown %q", check.query, id)
			}
			seen[id] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		for id, node := range accepted {
			if !seen[id] {
				var in, out, calls int
				err := db.QueryRow(d.query("SELECT tokens_in,tokens_out,llm_calls FROM {runs} WHERE id=?"), id).Scan(&in, &out, &calls)
				t.Errorf("%s: missing %s admitted by %s (usage %d/%d, calls %d, err %v)", check.query, id, node, in, out, calls, err)
			}
		}
	}
	t.Logf("%s: checked %d chats in %v", d.kind, count, time.Since(start))
}
