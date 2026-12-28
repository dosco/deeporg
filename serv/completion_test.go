package serv

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

func TestWorkspaceCompletion(t *testing.T) {
	s := testWorkspaceDirectory(t)
	ctx := externalWorkspaceContext(t, s, jwt.MapClaims{"sub": "operator"})
	p, _, err := s.workspaceMemberships(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := s.workspaceDirectory
	first, err := d.create(ctx, p, "First")
	if err != nil {
		t.Fatal(err)
	}
	second, err := d.create(ctx, p, "Second")
	if err != nil {
		t.Fatal(err)
	}
	_, members, err := s.workspaceMemberships(ctx)
	if err != nil || len(members) != 2 {
		t.Fatalf("members: %v %v", members, err)
	}
	grantFixtureWorkspaceLabel(t, s, first, members[0].owner())
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE widgets (id INTEGER PRIMARY KEY, price INTEGER)"); err != nil {
		t.Fatal(err)
	}
	conf := s.conf()
	conf.Core.Sources[0].Access.Read = core.AccessModeAuthenticated
	gj, err := core.NewGraphJin(&conf.Core, db)
	if err != nil {
		t.Fatal(err)
	}
	defer gj.Close()
	seedRuntime(s, runtimeSnapshot{conf: conf, gj: gj})
	s1 := &HttpService{}
	s1.Store(s)
	mux := http.NewServeMux()
	mux.Handle(routeCompletion, apiV1Handler(s1, nil, s1.apiV1Completion(), nil))
	mux.Handle(routeAccounts+"/", workspaceRoute(mux))
	request := func(id int64, body string, code int, want bool) {
		t.Helper()
		url := routeCompletion
		if id != 0 {
			url = fmt.Sprintf("%s/%d/graphql/complete", routeAccounts, id)
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), `"label":"price"`) != want {
			t.Fatalf("%s: %d %v %s", url, w.Code, w.Header(), w.Body.String())
		}
	}
	const field = `{"operation":"query","path":["widgets"],"scope":"field","prefix":"pr"}`
	request(first, field, 200, true)
	request(first, field+"{}", 400, false)
	request(first, strings.Repeat(" ", 8192)+field, 400, false)
	request(first, `{"operation":"query","scope":"field","role":"admin"}`, 400, false)
	request(second, field, 200, false)
	request(0, field, 400, false)
	if ok, err := d.setMember(ctx, first, p.id, "", members[0].MembershipID); !ok || err != nil {
		t.Fatal(err)
	}
	request(first, field, 404, false)
	if ok, err := d.setMember(ctx, first, p.id, "admin", 0); !ok || err != nil {
		t.Fatal(err)
	}
	request(first, field, 200, false)
}
