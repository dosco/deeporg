package serv

import (
	"bufio"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/sourcecap"
	"github.com/dosco/graphjin/serv/v4/internal/mcpcompat/mcp"
	"github.com/dosco/graphjin/serv/v4/internal/testredis"
	"github.com/redis/go-redis/v9"
	"modernc.org/sqlite"
)

// The child uses the HTTP chat handler, Ax lead, service GraphQL runtime and
// background dispatch loops. Only the model decisions and crash timing are scripted.
type crashFixture struct {
	t               *testing.T
	events          redis.UniversalClient
	replica, window string
}

// The parent observes boundaries over TCP. No child reads another process's
// files or uses the test signals to recover work.
func (f crashFixture) mark(name, value string) int64 {
	f.t.Helper()
	n, err := f.events.RPush(context.Background(), "test:"+name, value).Result()
	if err != nil {
		f.t.Errorf("record %s: %v", name, err)
	}
	return n
}

func (f crashFixture) beforeCleanupAck() {
	if f.mark("ack", f.replica) == 1 {
		f.mark("kill", f.window)
		select {}
	}
}

func (f crashFixture) block(window string) {
	if f.replica == "A" && strings.TrimPrefix(f.window, "mcp-") == window {
		f.mark("kill", f.window)
		select {}
	}
}

type crashModel struct {
	crashFixture
	*leadModelClient
	calls int
}

func (m *crashModel) Chat(ctx context.Context, req, opts map[string]ax.Value) (ax.Value, error) {
	m.calls++
	if m.calls == 2 {
		m.block("completed-worker")
		m.block("remote-worker")
		m.block("live-lead")
	}
	m.mark("model", m.replica)
	return m.leadModelClient.Chat(ctx, req, opts)
}

type crashDestination struct {
	gjagent.GraphRuntime
	crashFixture
}

func (d crashDestination) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	writing := gjagent.ContainsMutationOperation(stringArg(args, "query"))
	if writing {
		d.mark("destination", d.replica)
	} else {
		d.mark("read", d.replica)
	}
	result, err := d.GraphRuntime.ExecuteGraphQL(ctx, args)
	if writing {
		if err != nil {
			fmt.Fprintf(os.Stderr, "destination error: %v\n", err)
			return nil, err
		}
		// The SQL transaction has returned, but the enclosing agent tool
		// hasn't returned to the checkpoint writer yet.
		raw, _ := json.Marshal(result)
		d.mark("original", string(raw))
		if d.window == "live-worker" || (d.replica == "W" && d.window == "worker-kill") {
			d.mark("kill", d.window)
			select {}
		}
		d.block("store-receipt")
		d.block("source-receipt")
		d.block("wrong-receipt")
		d.block("missing-receipt")
		d.block("unconfirmed-write")
	} else {
		d.block("interrupted-read")
	}
	return result, err
}

type crashWorker struct {
	crashFixture
	runtime *serviceAgentRuntime
	reader  graphjinAgentRunner
}

func (w crashWorker) Run(ctx context.Context, req gjagent.Request) (gjagent.Response, error) {
	if req.Instruction == "How many orders are booked?" {
		return w.reader.Run(ctx, req)
	}
	w.mark("worker", w.replica)
	result, err := w.runtime.ExecuteGraphQL(ctx, map[string]any{"query": `mutation { sales_orders(insert:{status:"booked"}) { id status } }`})
	if err != nil {
		return gjagent.Response{}, err
	}
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), "booked") {
		return gjagent.Response{}, fmt.Errorf("write returned %s", raw)
	}
	if w.replica == "B" || w.window == "live-worker" {
		w.mark("recovered", string(raw))
	}
	w.block("completed-write")
	return gjagent.Response{Status: "answered", Answer: "Booked one order."}, nil
}

func TestChatCrashReplica(t *testing.T) {
	dir := os.Getenv("GJ_TEST_CHAT_DIR")
	if os.Getenv("GJ_TEST_CHAT_REPLICA") == "" {
		t.Skip("subprocess of TestChatSIGKILL")
	}
	events, err := openRedisClient(os.Getenv("DEEPORG_TASK_QUEUE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Close()
	f := crashFixture{t, events, os.Getenv("GJ_TEST_CHAT_REPLICA"), os.Getenv("GJ_TEST_CHAT_WINDOW")}
	server := testStoreServer{kind: os.Getenv("GJ_TEST_CHAT_DB"), addr: os.Getenv("GJ_TEST_CHAT_ADDR")}
	d := server.databases(dir, f.window)
	cleanup := f.window == "cleanup" || f.window == "live-cleanup"
	if cleanup && d.kind == "sqlite" {
		// Pause the acknowledgement inside SQLite. The destination delete
		// has committed and this transaction will roll back on SIGKILL.
		sqlite.MustRegisterScalarFunction("cleanup_boundary", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			f.beforeCleanupAck()
			return int64(1), nil
		})
	}
	dsn := d.dsn(d.store, false)
	db := d.open(t, dsn)
	if cleanup && d.kind != "sqlite" {
		db = sql.OpenDB(crashAckConnector{db.Driver(), dsn, f})
		defer db.Close()
	}
	businessDSN := d.dsn(d.sales, f.window == "unconfirmed-write")
	business := db
	if d.sales != d.store {
		business = d.open(t, businessDSN)
		if f.window == "before-commit" && f.replica == "A" {
			business = sql.OpenDB(crashAckConnector{business.Driver(), businessDSN, f})
			defer business.Close()
		}
	}
	load := f.window == "load" || f.window == liveLoadWindow
	if load {
		db.SetMaxOpenConns(8)
		db.SetMaxIdleConns(8)
		business.SetMaxOpenConns(3)
	}
	_, s := newSQLiteWatchServiceWithDBAndOptions(t, db, dsn, 10, func(c *Config) {
		c.Core.Sources[0] = d.source("app", dsn)
		c.Core.Sources[0].Default = true
		c.MCP.AllowMutations = true
		c.Core.Threads = core.ThreadsConfig{Enabled: true, RunLeaseSeconds: 2}
		if load {
			c.Core.Threads.RunLeaseSeconds = 6
		}
		if business != db {
			c.Core.Sources[0].Access.Write = ""
			c.Core.Sources = append(c.Core.Sources, d.source("salesdb", businessDSN))
		}
		if f.window == liveLoadWindow {
			c.Core.Mode = modeAgentic
			c.MCP.AllowRawQueries = true
			c.MCP.IncludeToolsWithAgent = true
			c.Core.Sources[1].Capabilities = map[string]bool{sourcecap.KeyDataWrite: true}
			c.Agent = liveLoadConfig(t)
		}
		c.ReviewDelegations = []ReviewDelegation{{UserID: "sales", Role: "analyst"}}
	})
	if err := s.initFS(); err != nil {
		t.Fatal(err)
	}
	s.dispatch, err = configuredTaskDispatch(s.conf())
	if err != nil {
		t.Fatal(err)
	}
	defer s.dispatch.close()
	if err := s.initArtifactsBeforeCore(); err != nil {
		t.Fatal(err)
	}
	if cleanup && f.replica == "A" && d.kind == "sqlite" {
		if _, err := db.Exec("CREATE TRIGGER pause_ack BEFORE DELETE ON _graphjin_chat_receipt_cleanup BEGIN SELECT cleanup_boundary(); END"); err != nil {
			t.Fatal(err)
		}
	}
	if business != db {
		s.dbs()["salesdb"] = business
	}
	startSQLiteWatchCore(t, s, db)
	if load {
		serveChatLoad(t, s, f)
		return
	}
	model := &crashModel{crashFixture: f, leadModelClient: &leadModelClient{}}
	if f.replica == "A" {
		model.responses = []ax.Value{leadAsks("Book one order"), leadAnswers("Booked one order.")}
		if f.window == "interrupted-read" {
			model.responses = []ax.Value{leadCode(`const r = await ask_graphjin({questions:["Book one order"]}); console.log(r)`), leadAsks("How many orders are booked?"), leadAnswers("Booked one order.")}
		}
	} else {
		model.responses = []ax.Value{leadCode(`final("delegated")`), leadAnswers("Booked one order.")}
	}
	s.agentClientFactory = func(gjagent.Config) (ax.AIClient, error) { return model, nil }
	newGraphJinAgentRunner = func(s *graphjinService, c gjagent.Config, _ ...gjagent.Option) (graphjinAgentRunner, error) {
		base, err := gjagent.NewCoreRuntime(s.gj(), c)
		if err != nil {
			return nil, err
		}
		runtime := &serviceAgentRuntime{s, crashDestination{base, f}, c}
		workerModel := &leadModelClient{}
		if f.replica == "A" {
			schema := map[string]string{"sqlite": "main", "postgres": "public", "mysql": d.sales, "mariadb": d.sales}[d.kind]
			workerModel.responses = []ax.Value{leadCode(`const d = await query_catalog({id:"table:salesdb:` + schema + `.sales_orders"}); const r=await execute_graphql({query:"query { sales_orders { count_id } }"}); await final("There is one order.",{rows:r.data});`)}
		}
		workerModel.responses = append(workerModel.responses, leadAnswers("There is one order."))
		reader, err := gjagent.New(s.gj(), c, gjagent.WithRuntime(runtime), gjagent.WithClientFactory(func(gjagent.Config) (ax.AIClient, error) { return workerModel, nil }))
		if err != nil {
			return nil, err
		}
		return crashWorker{f, runtime, reader}, nil
	}
	owner := s.ownerContext(context.Background(), "sales", "analyst", "")
	hs := &HttpService{}
	hs.Store(s)
	if f.replica == "A" {
		thread, err := s.createThread(owner, threadSpec{})
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := s.ownerContext(r.Context(), "sales", "analyst", "")
			if strings.HasPrefix(f.window, "mcp-") {
				var args map[string]any
				if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				ms := &mcpServer{service: s}
				result, err := ms.handleAskGraphJinAgent(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: mcpToolAskGraphJinAgent, Arguments: args}})
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				_ = json.NewEncoder(w).Encode(result)
				return
			}
			hs.Agent(nil).ServeHTTP(w, r.WithContext(ctx))
		}))
		defer server.Close()
		f.mark("endpoint", server.URL+routeAgent+" "+stringMapValue(thread, "id"))
	}
	s.startThreadSweeper(context.Background())
	if f.replica == "W" {
		f.mark("worker-ready", "W")
	}
	if f.replica == "B" || strings.HasPrefix(f.window, "live-") {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hs.AgentRuns(nil).ServeHTTP(w, r.WithContext(owner)) }))
		defer server.Close()
		f.mark("ready-"+f.replica, server.URL)
	}
	select {}
}

func TestChatSIGKILL(t *testing.T) {
	server := startTestStoreServer(t)
	for _, window := range []string{"live-lead", "live-worker", "live-cleanup", "remote-worker", "worker-kill", "completed-worker", "completed-write", "before-commit", "unconfirmed-write", "interrupted-read", "mcp-completed-worker", "source-receipt", "store-receipt", "wrong-receipt", "missing-receipt", "cleanup"} {
		t.Run(window, func(t *testing.T) {
			t.Parallel()
			rc := testredis.StartTCP(t, os.Getenv("GJ_TEST_CHAT_DB") != "")
			live := strings.HasPrefix(window, "live-")
			cleanup := window == "cleanup" || window == "live-cleanup"
			dir := t.TempDir()
			d := server.databases(dir, window)
			db, business := d.provision(t, window)
			logPath := filepath.Join(dir, "replicas.log")
			read := func(name string) string {
				if name == "replicas.log" {
					b, _ := os.ReadFile(logPath)
					return string(b)
				}
				items, err := rc.LRange(t.Context(), "test:"+name, 0, -1).Result()
				if err != nil {
					t.Fatal(err)
				}
				return strings.Join(items, "\n")
			}
			// Test binaries are killed before their race detector can
			// set an exit status. Check their output after reaping them.
			t.Cleanup(func() {
				if log := read("replicas.log"); strings.Contains(log, "WARNING: DATA RACE") {
					t.Errorf("race detected in a chat replica\n%s", log)
				}
			})
			wait := func(what string, done func() bool) {
				t.Helper()
				limit := time.Now().Add(50 * time.Second)
				for !done() {
					if time.Now().After(limit) {
						t.Fatalf("timed out awaiting %s\n%s", what, read("replicas.log"))
					}
					time.Sleep(25 * time.Millisecond)
				}
			}
			remote := window == "remote-worker" || window == "worker-kill"
			start := func(replica string) *exec.Cmd {
				workers := 1
				if (remote || window == "live-worker") && replica == "A" {
					workers = 0
				}
				return startChatReplica(t, server, rc, dir, logPath, window, replica, workers)
			}
			a := start("A")
			wait("first replica", func() bool { return len(strings.Fields(read("endpoint"))) == 2 })
			var w *exec.Cmd
			replicas := map[string]*exec.Cmd{"A": a}
			if live {
				// Never start a process after the kill. Both surviving peers
				// must be able to replay the final result from the store.
				for _, name := range []string{"B", "C"} {
					replicas[name] = start(name)
				}
				wait("three active replicas", func() bool {
					return read("ready-A") != "" && read("ready-B") != "" && read("ready-C") != ""
				})
			}
			if remote {
				w = start("W")
				wait("separate worker", func() bool { return read("worker-ready") == "W" })
			}
			endpoint := strings.Fields(read("endpoint"))
			reply := make(chan string, 1)
			go func() {
				req, err := http.NewRequest(http.MethodPost, endpoint[0], strings.NewReader(`{"instruction":"Book one order","thread_id":"`+endpoint[1]+`"}`))
				if err != nil {
					reply <- err.Error()
					return
				}
				req.Header.Set("Content-Type", "application/json")
				if window == "completed-worker" {
					req.Header.Set("Accept", "text/event-stream")
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					reply <- err.Error()
					return
				}
				defer resp.Body.Close()
				if window == "completed-worker" && resp.StatusCode == 200 {
					scanner := bufio.NewScanner(resp.Body)
					for scanner.Scan() {
						line := scanner.Text()
						if strings.HasPrefix(line, "data: ") && strings.Contains(line, chatRunPrefix) {
							// The browser closes its live response before the lead finishes.
							return
						}
					}
				}
				body, _ := io.ReadAll(resp.Body)
				reply <- string(body)
			}()
			wait("crash boundary", func() bool {
				select {
				case got := <-reply:
					if cleanup && strings.Contains(got, "Booked one order.") {
						return read("kill") == window
					}
					t.Fatalf("turn returned before crash: %.1800s\n%s", got, read("replicas.log"))
				default:
				}
				return read("kill") == window
			})
			victim := "A"
			if window == "live-worker" {
				victim = read("destination")
			} else if window == "live-cleanup" {
				victim = read("ack")
			}
			if replicas[victim] == nil || (window == "live-worker" && victim == "A") {
				t.Fatalf("expected one writer, got %q", victim)
			}
			if window != "worker-kill" {
				killChatReplica(t, replicas[victim])
				delete(replicas, victim)
			}
			if remote {
				killChatReplica(t, w)
			}
			var runID string
			var orders int
			if cleanup {
				var ready, remaining int
				if err := db.QueryRow(d.query("SELECT run_id,ready FROM {chat_receipt_cleanup}")).Scan(&runID, &ready); err != nil || ready != 1 {
					t.Fatalf("cleanup intent at kill: ready=%d error=%v", ready, err)
				}
				if err := business.QueryRow(d.query("SELECT count(*) FROM {chat_receipts}")).Scan(&remaining); err != nil || remaining != 0 {
					t.Fatalf("receipts at acknowledgement: %d (%v)", remaining, err)
				}
				var state string
				if err := db.QueryRow(d.query("SELECT status FROM {runs} WHERE id=?"), runID).Scan(&state); err != nil || state != runStatusDone {
					t.Fatalf("cleanup ran before settlement: %s (%v)", state, err)
				}
			} else if err := db.QueryRow(d.query("SELECT active_run_id FROM {threads} WHERE id=?"), endpoint[1]).Scan(&runID); err != nil {
				t.Fatal(err)
			}
			atKill := 1
			if window == "before-commit" {
				atKill = 0
			}
			if err := business.QueryRow("SELECT count(*) FROM sales_orders WHERE status='booked'").Scan(&orders); err != nil || orders != atKill {
				t.Fatalf("committed orders at kill = %d (%v)", orders, err)
			}
			if window == "before-commit" || window == "source-receipt" || window == "wrong-receipt" || window == "missing-receipt" || (live && !cleanup) {
				var receipts int
				if err := business.QueryRow(d.query("SELECT count(*) FROM {chat_receipts}")).Scan(&receipts); err != nil || receipts != 1 {
					t.Fatalf("destination receipts at kill = %d (%v)", receipts, err)
				}
				if window == "wrong-receipt" {
					if _, err := business.Exec(d.query("UPDATE {chat_receipts} SET proof='unrelated'")); err != nil {
						t.Fatal(err)
					}
				}
				if window == "missing-receipt" {
					if _, err := business.Exec(d.query("DROP TABLE {chat_receipts}")); err != nil {
						t.Fatal(err)
					}
				}
			}
			if !live {
				replicas = map[string]*exec.Cmd{"B": start("B")}
				wait("replacement HTTP endpoint", func() bool { return read("ready-B") != "" })
			}
			var status, reason string
			wait("second replica to settle "+runID, func() bool {
				err := db.QueryRow(d.query("SELECT status,error FROM {runs} WHERE id=?"), runID).Scan(&status, &reason)
				if err != nil {
					t.Fatal(err)
				}
				return runIsTerminal(status)
			})
			writer := "A"
			if remote {
				writer = "W"
			}
			if live {
				writer = read("destination")
				if writer != "A" && writer != "B" && writer != "C" {
					t.Fatalf("expected one destination call, got %q", writer)
				}
				t.Logf("killed %s, writer %s, workers %q, lead model %q", victim, writer, read("worker"), read("model"))
				if window == "live-lead" && !strings.ContainsAny(read("model"), "BC") {
					t.Error("no survivor resumed the lead")
				}
			}
			wantWorker := writer
			if window == "before-commit" {
				writer += "\nB"
				wantWorker = writer
			}
			if window == "before-commit" || window == "cleanup" || window == "source-receipt" || window == "completed-write" || live {
				wait("receipt cleanup", func() bool {
					var count int
					return db.QueryRow(d.query("SELECT count(*) FROM {chat_receipt_cleanup}")).Scan(&count) == nil && count == 0 &&
						business.QueryRow(d.query("SELECT count(*) FROM {chat_receipts}")).Scan(&count) == nil && count == 0
				})
				if cleanup {
					first, retry, ok := strings.Cut(read("ack"), "\n")
					if !ok || first != victim || replicas[retry] == nil || strings.ContainsAny(read("model"), "BC") {
						t.Fatalf("cleanup attempts %q model %q", read("ack"), read("model"))
					}
					t.Logf("cleanup resumed on %s after killing %s during acknowledgement", retry, first)
				}
			}
			if window == "wrong-receipt" {
				var proof string
				if err := business.QueryRow(d.query("SELECT proof FROM {chat_receipts}")).Scan(&proof); err != nil || proof != "unrelated" {
					t.Fatalf("mismatched receipt changed: %q (%v)", proof, err)
				}
			}
			if window == "completed-write" || window == "store-receipt" || window == "source-receipt" || window == "worker-kill" || window == "live-worker" {
				wantWorker = writer + "\nB"
				if live {
					_, retry, ok := strings.Cut(read("worker"), "\n")
					if !ok || replicas[retry] == nil {
						t.Fatalf("expected one surviving worker to recover, got %q", read("worker"))
					}
					wantWorker = writer + "\n" + retry
				}
				if read("original") == "" || read("original") != read("recovered") {
					t.Errorf("original result %q, recovered %q", read("original"), read("recovered"))
				}
			}
			if got := read("worker"); got != wantWorker {
				t.Errorf("worker invocations %q want %q", got, wantWorker)
			}
			if window == "interrupted-read" && read("read") != "A\nB" {
				t.Errorf("read attempts %q", read("read"))
			}
			if got := read("destination"); got != writer {
				t.Errorf("destination called by %q", got)
			}
			if err := business.QueryRow("SELECT count(*) FROM sales_orders").Scan(&orders); err != nil || orders != 1 {
				t.Fatalf("orders after recovery = %d (%v)", orders, err)
			}
			wantState, wantAnswer := runStatusDone, "Booked one order."
			if window == "unconfirmed-write" || window == "wrong-receipt" || window == "missing-receipt" {
				wantState, wantAnswer = runStatusFailed, errChatUncertain.Error()
				if read("model") != "A" {
					t.Error("unconfirmed write reached model on replacement")
				}
			}
			if window == "missing-receipt" || window == "store-receipt" {
				a, err := inspectChatReceiptTable(t.Context(), business, d.kind)
				if err != nil || a.exists {
					t.Fatalf("unexpected receipt table after %s: %+v, %v", window, a, err)
				}
			}
			if status != wantState {
				t.Errorf("settled state %q reason %q; model calls %q\n%s", status, reason, read("model"), read("replicas.log"))
			}
			client := http.Client{Timeout: 4 * time.Second}
			for name := range replicas {
				res, err := client.Get(read("ready-"+name) + routeAgentRuns + runID + "/events")
				if err != nil {
					t.Fatal(err)
				}
				events, readErr := io.ReadAll(res.Body)
				_ = res.Body.Close()
				if res.StatusCode != http.StatusOK || readErr != nil || strings.Count(string(events), "event: complete") != 1 || !strings.Contains(string(events), wantAnswer) {
					t.Errorf("reconnected stream: %d %.700s %v", res.StatusCode, events, readErr)
				}
			}
			var total, assistants, completed int
			var answer string
			if err := db.QueryRow(d.query("SELECT count(*),count(CASE WHEN role='assistant' THEN 1 END),max(CASE WHEN role='assistant' THEN content END) FROM {messages} WHERE run_id=?"), runID).Scan(&total, &assistants, &answer); err != nil || total != 2 || assistants != 1 || answer != wantAnswer {
				t.Errorf("messages=%d assistants=%d answer=%q err=%v", total, assistants, answer, err)
			}
			if err := db.QueryRow(d.query("SELECT count(*) FROM {run_events} WHERE run_id=? AND kind='complete'"), runID).Scan(&completed); err != nil || completed != 1 {
				t.Errorf("terminal events=%d err=%v", completed, err)
			}
		})
	}
}

// Background chat authority is bound to the immutable membership and local
// login instance. A second account or a new grant to the same person cannot
// inherit an earlier turn and its saved results.
func TestChatResumeChecksOriginalMembership(t *testing.T) {
	s, admin := workspaceInviteFixture(t)
	d := s.workspaceDirectory
	person, err := s.accounts.create(t.Context(), "sales-member@example.test", inviteTestPassword, accountRoleUser)
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.register(t.Context(), s.localPrincipal(person))
	if err != nil {
		t.Fatal(err)
	}
	set := func(role string) {
		t.Helper()
		if ok, err := d.setMember(t.Context(), admin.account, p.id, role, admin.membership); !ok || err != nil {
			t.Fatalf("membership change: %v", err)
		}
	}
	set("member")
	rows, err := d.memberships(t.Context(), p)
	if err != nil || len(rows) != 1 {
		t.Fatalf("membership: %v", err)
	}
	m := rows[0]
	user := context.WithValue(t.Context(), localAccountKey{}, person.ID)
	user = context.WithValue(user, localAccountInstanceKey{}, person.InstanceID)
	user = context.WithValue(user, localAccountEmailKey{}, person.Email)
	user = s.workspaceContext(s.applyIdentityContext(user), p, m)
	in := chatInput{Owner: m.owner(), Account: m.account(), Role: runtimeRoleClass(user), Scope: chatScope(user)}
	restored, grant, err := s.chatOwner(in)
	if err != nil || grant == "" || chatScope(restored) != in.Scope || localAccountInstance(restored) != person.InstanceID {
		t.Fatalf("original grant did not resume: %v", err)
	}
	other, err := d.create(t.Context(), p, "Other account")
	if err != nil {
		t.Fatal(err)
	}
	wrong := in
	wrong.Account = fmt.Sprint(other)
	if _, _, err = s.chatOwner(wrong); err == nil {
		t.Fatal("accepted membership from another account")
	}
	set("")
	if _, _, err = s.chatOwner(in); err == nil {
		t.Fatal("removed member could resume")
	}
	set("member")
	if _, _, err = s.chatOwner(in); err == nil {
		t.Fatal("re-enrollment restored the old chat grant")
	}
}

func startChatReplica(t *testing.T, server testStoreServer, rc *redis.Client, dir, logPath, window, replica string, workers int) *exec.Cmd {
	t.Helper()
	log, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestChatCrashReplica$", "-test.v")
	cmd.Dir = t.TempDir()
	dbDir := ""
	if server.kind == "sqlite" {
		dbDir = dir // Only SQLite needs the database files themselves.
	}
	cmd.Env = append(os.Environ(),
		"GJ_TEST_CHAT_DB="+server.kind, "GJ_TEST_CHAT_ADDR="+server.addr,
		"GJ_TEST_CHAT_DIR="+dbDir, "GJ_TEST_CHAT_REPLICA="+replica, "GJ_TEST_CHAT_WINDOW="+window,
		"DEEPORG_TASK_QUEUE=crash", "DEEPORG_TASK_QUEUE_URL=redis://:"+rc.Options().Password+"@"+rc.Options().Addr,
		"DEEPORG_TASK_QUEUE_TARGET=", fmt.Sprintf("DEEPORG_TASK_QUEUE_WORKERS=%d", workers),
		"DEEPORG_TASK_QUEUE_HTTP_KEY=", "DEEPORG_REDIS_CLUSTER=false",
	)
	cmd.Stdout, cmd.Stderr = log, log
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = log.Close()
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return cmd
}

func killChatReplica(t *testing.T, a *exec.Cmd) {
	t.Helper()
	if err := a.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := a.Wait(); err == nil || a.ProcessState.Success() {
		t.Fatal("replica survived SIGKILL")
	}
}
