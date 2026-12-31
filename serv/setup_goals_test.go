package serv

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4/gql"
)

func TestSetupGoalPlanningUsesSettingsRevision(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store.db")
	appPath := createSQLiteDBFile(t, "goal-setup.db", true)
	doc := fmt.Sprintf(`sources:
  - name: app
    kind: database
    type: sqlite
    path: %q
    default: true
    access: {read: public, write: authenticated}
`, appPath)
	if err := WriteStoredConfig(ctx, storePath, testSealKey, doc); err != nil {
		t.Fatal(err)
	}
	version, err := StoredConfigVersion(ctx, storePath)
	if err != nil {
		t.Fatal(err)
	}
	conf, err := NewConfig("mode: agentic\n"+doc, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	conf.DataDir = dir
	conf.SetStore(storePath, testSealKey)
	conf.SetStoreVersion(version)
	s, err := newGraphJinService(conf, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeTestService(s) })
	admin := context.WithValue(configAdminCtx(), installationAuthorityKey{}, "admin")
	call := func(actor context.Context, method, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, routeSetupGoals, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		s.setupGoals(w, req, func(http.ResponseWriter, *http.Request) (context.Context, error) { return actor, nil })
		return w
	}
	payload := fmt.Sprintf(`{"version":%q,"actions":[{"name":"renameUser","source":"app","table":"users","require":"{\"name\":\"Ada\"}","set":"{\"name\":\"Grace\"}"}],"state_machines":[]}`, version)
	if w := call(approvalUserCtx("user_1"), http.MethodPatch, payload); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin goal setup status %d", w.Code)
	}
	if w := call(admin, http.MethodPatch, strings.Replace(payload, "Grace", "", 1)+"!"); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid payload status %d", w.Code)
	}
	if w := call(admin, http.MethodPatch, payload); w.Code != http.StatusOK {
		t.Fatalf("save goals status %d: %s", w.Code, w.Body)
	}
	if w := call(admin, http.MethodPatch, payload); w.Code != http.StatusConflict {
		t.Fatalf("stale goal save status %d: %s", w.Code, w.Body)
	}
	if w := call(admin, http.MethodGet, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "renameUser") {
		t.Fatalf("read goals status %d: %s", w.Code, w.Body)
	}
	q, vars, err := gql.Goal(gql.From("users").Database("app").ByID(1).Want(gql.Values{"name": "Grace"})).Build()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.gj().PlanGoal(approvalUserCtx("user_1"), q.String(), vars, nil)
	if err != nil || len(plan.Steps) != 1 || plan.Steps[0].Action != "renameUser" {
		t.Fatalf("saved action does not plan: %+v %v", plan, err)
	}
}
