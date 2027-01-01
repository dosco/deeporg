package serv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPermissionDisclosureBrowser(t *testing.T) {
	if os.Getenv("GJ_PERMISSION_BROWSER") != "1" {
		t.Skip("set GJ_PERMISSION_BROWSER=1 with Chrome and Playwright installed")
	}
	exerciseSection(t, "browser")
}

// Supply only the fixed, synthetic reader identity. No installation, model,
// external invitation or privileged account endpoint is available here.
func checkPermissionBrowser(t *testing.T, h *HttpService, reader context.Context, account string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	node := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "node", args...)
		cmd.Dir = "web"
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("browser check %v: %s", err, output)
		}
	}
	page := filepath.Join(t.TempDir(), "access.html")
	node("usability/build.mjs", page, "--release")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, page) })
	base := routeAccounts + "/" + account
	run := h.permissionHTTP(nil)
	for _, path := range []string{routePermissions, routePermissions + "/use"} {
		mux.HandleFunc(base+strings.TrimPrefix(path, "/api/v1"), func(w http.ResponseWriter, r *http.Request) {
			r.URL.Path = path
			run.ServeHTTP(w, r.WithContext(reader))
		})
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	node("usability/check-release.mjs", server.URL+"/?account="+account)
}
