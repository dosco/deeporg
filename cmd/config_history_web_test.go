package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v4"
	"go.uber.org/zap/zapcore"
)

func TestWebSetupRestoresInstallationSettings(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	_, home := inEmptyDir(t)
	const setupToken = "history-setup-token"
	t.Setenv("DEEPORG_SETUP_TOKEN", setupToken)
	sc, err := loadStartConfig()
	if err == nil {
		err = sc.storeWritable()
	}
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	appPath := filepath.Join(home, "private-db-location.sqlite3")
	seedFirstBootDatabase(t, appPath)
	write := func(name, from string) string {
		t.Helper()
		doc := fmt.Sprintf("sources:\n  - name: %s\n    kind: database\n    type: sqlite\n    default: true\n    path: %q\n", name, appPath)
		version, err := serv.WriteStoredConfigIfVersion(ctx, sc.Store, sc.sealKey(), doc, from)
		if err != nil {
			t.Fatal(err)
		}
		return version
	}
	earlier := write("earlier", "none")
	current := write("replacement", earlier)
	boot := func() (string, func(), <-chan struct{}) {
		t.Helper()
		applied := make(chan struct{})
		conf, err := loadStartFlowConfig(sc)
		if err != nil {
			t.Fatal(err)
		}
		hs, err := serv.NewGraphJinService(conf,
			serv.OptionSetLogOutput(zapcore.AddSync(&lockedBuffer{})),
			serv.OptionSetConfigApplier(func() error { close(applied); return nil }),
		)
		if err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		if err := hs.Attach(mux); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(mux)
		return server.URL, func() { server.Close(); hs.Close() }, applied //nolint:errcheck
	}

	base, stop, _ := boot()
	defer func() { stop() }()
	status, body, admin := accountsPost(t, base+"/api/v1/setup/admin", "", map[string]string{
		"token": setupToken, "email": "ada@example.com", "password": "a long enough password",
	})
	if status != http.StatusOK || admin == "" {
		t.Fatalf("setup administrator: %d %s", status, body)
	}
	_, body, _ = accountsPost(t, base+"/api/v1/setup/invites", admin, map[string]string{"email": "sam@example.com"})
	var invite struct{ Link string }
	connectJSON(t, body, &invite)
	link, err := url.Parse(invite.Link)
	if err != nil || link.Query().Get("token") == "" {
		t.Fatal("no invite link")
	}
	status, body, member := accountsPost(t, base+"/api/v1/setup/invite", "", map[string]string{
		"token": link.Query().Get("token"), "password": "another long password",
	})
	if status != http.StatusOK || member == "" {
		t.Fatalf("accept invite: %d %s", status, body)
	}

	const path = "/api/v1/setup/history"
	restore := func(cookie, version string) int {
		t.Helper()
		status, _, _ := accountsPost(t, base+path, cookie, map[string]string{"revision": earlier, "version": version})
		return status
	}
	for _, denied := range []struct {
		cookie string
		want   int
	}{
		{"", http.StatusUnauthorized},
		{member, http.StatusForbidden},
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Cookie", denied.cookie)
		res, err := firstBootClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close() //nolint:errcheck
		if res.StatusCode != denied.want || restore(denied.cookie, current) != denied.want {
			t.Fatalf("unauthorized history or restore (GET %d, want %d)", res.StatusCode, denied.want)
		}
	}
	history := accountsGet(t, base+path, admin)
	var page struct {
		CurrentRevision string `json:"current_revision"`
		Revisions       []struct {
			Revision string
			Actor    string
			Restored string `json:"restored_from"`
		}
	}
	connectJSON(t, history, &page)
	if page.CurrentRevision != current || len(page.Revisions) != 2 || page.Revisions[1].Revision != earlier {
		t.Fatalf("unexpected settings history: %s", history)
	}
	if strings.Contains(history, appPath) || strings.Contains(history, "snapshot") || strings.Contains(history, "credential") {
		t.Fatal("settings history included private settings")
	}
	if got := restore(admin, ""); got != http.StatusBadRequest {
		t.Fatalf("restore without a revision guard returned %d", got)
	}

	latest := write("other_admin", current)
	if got := restore(admin, current); got != http.StatusConflict {
		t.Fatalf("stale restore returned %d", got)
	}
	if got := restore(admin, latest); got != http.StatusConflict {
		t.Fatalf("replica without the latest settings accepted a restore: %d", got)
	}
	stop()

	var applied <-chan struct{}
	base, stop, applied = boot()
	status, body, _ = accountsPost(t, base+path, admin, map[string]string{"revision": earlier, "version": latest})
	if status != http.StatusOK || !strings.Contains(body, `"restarting":true`) {
		t.Fatalf("restore the earlier settings: %d %s", status, body)
	}
	var reply struct{ Revision string }
	connectJSON(t, body, &reply)
	if reply.Revision == "" || reply.Revision == earlier || reply.Revision == latest {
		t.Fatalf("restore did not create a new revision: %s", body)
	}
	select {
	case <-applied:
	case <-time.After(5 * time.Second):
		t.Fatal("restore did not schedule the configuration reload")
	}
	stop()

	// The restarted process can inherit the previous model key. The
	// restored snapshot has no stored key, so startup must clear it.
	t.Setenv(serv.StoredModelKeyEnv, "previous-model-key")
	base, stop, _ = boot()
	if os.Getenv(serv.StoredModelKeyEnv) != "" {
		t.Fatal("the restarted server retained the previous model key")
	}
	body = accountsGet(t, base+"/api/v1/setup/details", admin)
	if !strings.Contains(body, `"name":"earlier"`) || !strings.Contains(body, `"access_revision":"`+reply.Revision+`"`) {
		t.Fatalf("the server did not load the restored settings: %s", body)
	}
	connectJSON(t, accountsGet(t, base+path, admin), &page)
	if page.CurrentRevision != reply.Revision || page.Revisions[0].Restored != earlier || page.Revisions[0].Actor == "" {
		t.Fatalf("missing history for the restore: %+v", page)
	}
}
