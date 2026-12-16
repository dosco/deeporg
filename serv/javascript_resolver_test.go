package serv

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v3"
	"github.com/spf13/afero"
)

func TestJavaScriptResolverJoin(t *testing.T) {
	parsed, err := NewConfig(`
resolvers:
  - name: badge
    type: javascript
    table: users
    column: id
    script: badge.js
`, "yaml")
	if err != nil {
		t.Fatal(err)
	}
	s := newArtifactOverlayTestServiceWithOptions(t, map[string]string{
		"/resolvers/badge.js": `function resolve({id}) { return {label: "Member " + id, internal: true}; }`,
	}, core.ArtifactsConfig{}, func(conf *Config) {
		conf.Core.Resolvers = parsed.Core.Resolvers
	})
	res, err := s.gj().GraphQL(artifactUserCtx("1"), `query { users(id: 1) { badge { label } } }`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(res.Data); !strings.Contains(got, "Member 1") || strings.Contains(got, "internal") {
		t.Fatalf("unexpected selection %s", got)
	}
}

func TestJavaScriptResolverIsolation(t *testing.T) {
	fs := newAferoFS(afero.NewMemMapFs(), "/")
	factory := javascriptResolverFactory(fs)
	if err := fs.Put("resolvers/bad.js", []byte("function (")); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"../workflows/a.js", "/other.js", "a.txt", "missing.js", "bad.js"} {
		if _, err := factory(core.ResolverProps{"script": file}); err == nil {
			t.Errorf("accepted invalid resolver %s", file)
		}
	}
	if err := fs.Put("resolvers/test.js", []byte(`let n = 0;
		function resolve({id}) { if (id === "slow") { for (;;) {} } return {n: ++n}; }`)); err != nil {
		t.Fatal(err)
	}
	r, err := factory(core.ResolverProps{"script": "test.js"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if _, err := r.Resolve(ctx, core.ResolverReq{ID: "slow"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected interrupted resolver, got %v", err)
	}
	for range 2 {
		out, err := r.Resolve(context.Background(), core.ResolverReq{ID: "fast"})
		if err != nil || string(out) != `{"n":1}` {
			t.Fatalf("unexpected state %s, err %v", out, err)
		}
	}
}

func TestJavaScriptResolverRejectsNonJSONResults(t *testing.T) {
	fs := newAferoFS(afero.NewMemMapFs(), "/")
	factory := javascriptResolverFactory(fs)
	for _, source := range []string{
		"function resolve() {}",
		"async function resolve() { return {label: 'pending'} }",
		"function resolve() { let obj = {}; obj.self = obj; return obj }",
	} {
		if err := fs.Put("resolvers/invalid.js", []byte(source)); err != nil {
			t.Fatal(err)
		}
		r, err := factory(core.ResolverProps{"script": "invalid.js"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Resolve(t.Context(), core.ResolverReq{}); err == nil {
			t.Errorf("silently accepted %s", source)
		}
	}
}
