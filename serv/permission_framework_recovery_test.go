package serv

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"modernc.org/sqlite"
)

// Abruptly terminate a disposable process in the real batch handler. The
// parent opens a new connection to the surviving installation and checks
// both child identities and the replay receipt. No production crash switch.
func TestPermissionBatchRestart(t *testing.T) {
	type evidence struct {
		Account            int64
		Batch, Fingerprint string
		Children           []string
	}
	const boundaryExit = 86
	if cut := os.Getenv("GJ_TEST_ROSTER_CUT"); cut != "" {
		sqlite.MustRegisterScalarFunction("roster_cut", 0, func(*sqlite.FunctionContext, []driver.Value) (driver.Value, error) {
			os.Exit(boundaryExit)
			return nil, nil
		})
		x := frameworkLogin(t, "Give temporary access", false)
		s := x.f.service
		s.conf().PermissionWorkflows.TeamReports = true
		other := enrollReportContact(t, x.f, "rae@example.test")
		ctx := x.f.scope(t.Context(), x.f.ops)
		a := managedPermissionActor(workspaceGrant{member: x.f.ops, principal: x.f.principal})
		now := time.Now().Unix()
		c := permissionBatchCommand{Request: taskRandomHex(), Report: x.report.ID, Purpose: "Coverage", Recipients: []permissionBatchRecipient{
			{x.person.owner(), permissionWindow{now, now + 1200, 1}},
			{other.owner(), permissionWindow{now, now + 2400, 2}},
		}}
		preview, err := s.changePermissionBatch(ctx, a, c, true)
		if err != nil || len(preview.Grants) != 2 {
			t.Fatal("preview", err)
		}
		c.Review = preview.Review
		e := evidence{a.account, preview.Batch, documentHash("team-report-batch/v1", c), []string{preview.Grants[0].ID, preview.Grants[1].ID}}
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(os.TempDir(), "roster.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
		if cut == "first-child" {
			// SQLite-only fault injection, after the first child row and event
			// exist inside the transaction and before any commit is possible.
			if _, err = s.workspaceDirectory.db.ExecContext(ctx, `CREATE TRIGGER roster_interrupt AFTER INSERT ON _graphjin_workspace_permission_events WHEN NEW.action='issue' BEGIN SELECT roster_cut(); END`); err != nil {
				t.Fatal(err)
			}
		}
		result, err := s.changePermissionBatch(ctx, a, c, false)
		if err != nil || len(result.Grants) != 2 {
			t.Fatal("commit", err)
		}
		if cut == "before-response" {
			os.Exit(boundaryExit)
		}
		t.Fatal("missed crash boundary")
	}
	for _, cut := range []string{"first-child", "before-response"} {
		t.Run(cut, func(t *testing.T) {
			dir := t.TempDir()
			child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPermissionBatchRestart$")
			child.Env = append(os.Environ(), "TMPDIR="+dir, "TMP="+dir, "TEMP="+dir, "GJ_TEST_ROSTER_CUT="+cut)
			out, err := child.CombinedOutput()
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() != boundaryExit {
				t.Fatalf("child: %v %.460s", err, out)
			}
			var e evidence
			data, err := os.ReadFile(filepath.Join(dir, "roster.json"))
			if err != nil || json.Unmarshal(data, &e) != nil || len(e.Children) != 2 || e.Children[0] == e.Children[1] {
				t.Fatal("missing reviewed IDs", err)
			}
			var stores []string
			err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
				if err == nil && d.Name() == "store.sqlite3" {
					stores = append(stores, path)
				}
				return err
			})
			if err != nil || len(stores) != 1 {
				t.Fatal(stores, err)
			}
			db, err := sql.Open("sqlite", stores[0])
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			d := workspaceDirectory{db: db, dbType: "sqlite", schema: "_graphjin"}
			if err = d.init(t.Context()); err != nil {
				t.Fatal(err)
			}
			a := permissionActor{manage: true}
			a.account = e.Account
			receipt, err := d.permissionReplay(t.Context(), db, a, e.Batch, e.Fingerprint)
			if err != nil || cut == "first-child" && receipt != "" || cut == "before-response" && receipt != e.Batch {
				t.Fatal("receipt", receipt, err)
			}
			for _, id := range e.Children {
				p, err := d.permission(t.Context(), db, e.Account, id)
				if cut == "first-child" {
					if !errors.Is(err, errAccessResourceUnavailable) {
						t.Fatal("uncommitted grant survived", err)
					}
				} else if err != nil || p.Batch != e.Batch || p.Used != 0 || p.Kind != teamReportGrant {
					t.Fatal("missing committed child", err)
				}
			}
		})
	}
}

func TestPermissionBatchSizes(t *testing.T) {
	x := frameworkLogin(t, "Give temporary access", false)
	s := x.f.service
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	defer provider.Shutdown(t.Context())
	s.tracer = provider.Tracer("permission-release")
	samples := 1
	if n := os.Getenv("GJ_PERMISSION_BATCH_SAMPLES"); n != "" {
		var err error
		if samples, err = strconv.Atoi(n); err != nil || samples < 1 || samples > 100 {
			t.Fatal("choose 1 to 100 samples")
		}
	}
	s.conf().PermissionWorkflows.TeamReports = true
	c := permissionBatchCommand{Purpose: "Shift cover", Report: x.report.ID}
	for i := 0; i < 100; i++ {
		m := enrollReportContact(t, x.f, fmt.Sprintf("shift%d@example.test", i))
		now := time.Now().Unix()
		c.Recipients = append(c.Recipients, permissionBatchRecipient{m.owner(), permissionWindow{now, now + 1800, 1}})
	}
	for _, size := range []int{1, 10, 50, 100} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			var previews, commits, locks []time.Duration
			var reads, writes []int64
			for range samples {
				cmd := c
				cmd.Request = taskRandomHex()
				cmd.Recipients = cmd.Recipients[:size]
				initial := x.dbCalls.Load()
				start := time.Now()
				if size > maxGrantBatch {
					x.reject(routePermissionBatch+"/preview", cmd)
					previews = append(previews, time.Since(start))
					reads = append(reads, x.dbCalls.Load()-initial)
					continue
				}
				var preview, result permissionBatchResult
				x.send(routePermissionBatch+"/preview", cmd, &preview)
				previews = append(previews, time.Since(start))
				reads = append(reads, x.dbCalls.Load()-initial)
				if len(preview.Grants) != size || preview.Review == "" {
					t.Fatal("incomplete roster")
				}
				cmd.Review = preview.Review
				before := len(recorder.Ended())
				initial = x.dbCalls.Load()
				start = time.Now()
				x.send(routePermissionBatch, cmd, &result)
				commits = append(commits, time.Since(start))
				writes = append(writes, x.dbCalls.Load()-initial)
				var held time.Duration
				for _, span := range recorder.Ended()[before:] {
					if span.Name() == "permissions.account.locked" {
						held += span.EndTime().Sub(span.StartTime())
					}
				}
				if held <= 0 || held > commits[len(commits)-1] || writes[len(writes)-1] <= 0 {
					t.Fatalf("missing or invalid lock and dispatch measurements: %v / %v", held, writes)
				}
				locks = append(locks, held)
				if len(result.Grants) != size {
					t.Fatal("partial group")
				}
			}
			t.Logf("size=%d n=%d preview=%s preview_calls=%s commit=%s commit_calls=%s locked=%s",
				size, samples, permissionQuantiles(previews), permissionQuantiles(reads), permissionQuantiles(commits), permissionQuantiles(writes), permissionQuantiles(locks))
		})
	}
}

func permissionQuantiles[T ~int64](values []T) string {
	if len(values) == 0 {
		return "none"
	}
	slices.Sort(values)
	return fmt.Sprintf("p50:%v,p95:%v", values[(len(values)-1)/2], values[(95*len(values)-1)/100])
}

// GJ_TEST_CHAT_DB selects the repository's disposable installation store.
// The fixture has no business tables. Only directory, claim and receipt
// semantics are being compared across dialects.
func TestPermissionStoreDialect(t *testing.T) {
	server, db := migrationDB(t)
	ctx := t.Context()
	d := &workspaceDirectory{db: db, dbType: server.kind, schema: defaultStoreSchema}
	if err := d.init(ctx); err != nil {
		t.Fatal(err)
	}
	s := seedRuntime(&graphjinService{workspaceDirectory: d}, runtimeSnapshot{conf: &Config{}})
	owner, err := d.register(ctx, workspacePrincipal{key: "shift-owner"})
	if err != nil {
		t.Fatal(err)
	}
	account, err := d.create(ctx, owner, "Support")
	if err != nil {
		t.Fatal(err)
	}
	members, err := d.memberships(ctx, owner)
	if err != nil || len(members) != 1 {
		t.Fatal(members, err)
	}
	a := managedPermissionActor(workspaceGrant{principal: owner, member: members[0]})
	policy, err := d.currentPolicy(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	p := permission{Kind: "record", ID: taskRandomHex(), Policy: policy.Version, Name: "Follow order", Issuer: a.membership, Recipient: a.membership, Revision: 1, Authority: 1, Limit: 1, Starts: now.Unix(), Expires: now.Add(time.Hour).Unix()}
	insert := func(rollback bool) error {
		return s.permissionTx(ctx, a, policy.Version, "", func(ctx context.Context, tx *sql.Tx) error {
			if err := d.savePermission(ctx, tx, a, p, p.ID, documentHash(p), "delegate", now); err != nil {
				return err
			}
			if rollback {
				return errPermissionEnded
			}
			return nil
		})
	}
	if err := insert(true); !errors.Is(err, errPermissionEnded) {
		t.Fatal("rollback", err)
	}
	if _, err := d.permission(ctx, db, account, p.ID); !errors.Is(err, errAccessResourceUnavailable) {
		t.Fatal("grant after rollback", err)
	}
	if err := insert(false); err != nil {
		t.Fatal(err)
	}
	barrier := make(chan struct{})
	result := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			<-barrier
			result <- s.permissionTx(ctx, a, policy.Version, "", func(ctx context.Context, tx *sql.Tx) error {
				row, err := d.permission(ctx, tx, account, p.ID)
				if err != nil {
					return err
				}
				if row.state(time.Now()) != "active" {
					return errPermissionEnded
				}
				row.claim(time.Now())
				return d.savePermission(ctx, tx, a, row, taskRandomHex(), documentHash(row), "open", time.Now())
			})
		}()
	}
	close(barrier)
	first, second := <-result, <-result
	if first != nil && second == nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, errPermissionEnded) {
		t.Fatalf("last use: %v, %v", first, second)
	}
	if err := d.init(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := d.permission(ctx, db, account, p.ID)
	if err != nil || got.Used != 1 || got.Revision != 2 {
		t.Fatal("claim after restart", got, err)
	}
	if replay, err := d.permissionReplay(ctx, db, a, p.ID, documentHash(p)); err != nil || replay != p.ID {
		t.Fatal("missing receipt", err)
	}
	if _, err := d.permissionReplay(ctx, db, a, p.ID, "altered"); !errors.Is(err, errWorkspacePolicyConflict) {
		t.Fatal("accepted conflicting retry", err)
	}
	for _, role := range []string{"member", "admin"} {
		m := members[0]
		m.Role = role
		rows, err := d.permissionHistoryRows(ctx, m)
		if err != nil {
			t.Fatal(err)
		}
		var claims, grants int
		for _, row := range rows {
			switch row["action"] {
			case "open":
				claims++
			case "delegate":
				grants++
			}
		}
		if claims != 1 || grants != 1 {
			t.Fatalf("%s audit after rollback, contention and restart = %v", role, rows)
		}
	}
}
