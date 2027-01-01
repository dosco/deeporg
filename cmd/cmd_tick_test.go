package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v4"
	"go.uber.org/zap/zapcore"
)

func TestTickCommandUsesInstallationStore(t *testing.T) {
	inEmptyDir(t)
	const setupToken = "scheduler-command-setup"
	t.Setenv("DEEPORG_SETUP_TOKEN", setupToken)
	t.Setenv("DEEPORG_SCHEDULER_MODE", "external")
	t.Setenv("DEEPORG_SCHEDULER_TICK_TOKEN", "")
	t.Setenv("DEEPORG_TASK_QUEUE", "")
	start, err := loadStartConfig()
	if err != nil {
		t.Fatal(err)
	}
	conf, err := loadStartFlowConfig(start)
	if err != nil {
		t.Fatal(err)
	}
	hs, err := serv.NewGraphJinService(conf, serv.OptionSetLogOutput(zapcore.AddSync(&lockedBuffer{})))
	if err != nil {
		t.Fatal(err)
	}
	defer hs.Close() //nolint:errcheck
	mux := http.NewServeMux()
	if err := hs.Attach(mux); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	status, body, cookie := accountsPost(t, server.URL+"/api/v1/setup/admin", "", map[string]any{
		"token": setupToken, "email": "owner@example.com", "password": "strong test password",
	})
	if status != http.StatusOK || cookie == "" {
		t.Fatalf("create owner: %d %s", status, body)
	}
	raw := accountsGraphQL(t, server.URL, cookie, `mutation {
		gj_watch(insert: {
			name: "monday_reminder"
			schedule: { cron: "30 16 * * 1", timezone: "America/Vancouver" }
			delivery_json: { kind: "inbox" }
		}) { id }
	}`)
	var result struct {
		Data struct {
			Watch struct{ ID string } `json:"gj_watch"`
		}
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Data.Watch.ID == "" {
		t.Fatalf("save scheduled watch: %s (%v)", raw, err)
	}
	server.Close()
	if err := hs.Close(); err != nil {
		t.Fatal(err)
	}

	// Re-open the stored installation independently of the serving process.
	db, err := sql.Open("sqlite", start.Store)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck
	id := result.Data.Watch.ID
	due := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	if _, err := db.ExecContext(t.Context(), `UPDATE "_graphjin_watches" SET next_fire_at = ? WHERE id = ?`, due, id); err != nil {
		t.Fatal(err)
	}
	cmd := newRootCmd()
	cmd.SetArgs([]string{"tick"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Fired 1 scheduled watch event") {
		t.Fatalf("unexpected tick output: %q", out.String())
	}
	var delivery string
	if err := db.QueryRowContext(t.Context(), `SELECT delivery_status FROM "_graphjin_watch_events" WHERE watch_id = ?`, id).Scan(&delivery); err != nil || delivery != "delivered" {
		t.Fatalf("delivery status = %q, error = %v", delivery, err)
	}
}
