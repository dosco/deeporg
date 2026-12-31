package serv

import (
	"strings"
	"testing"
)

// Every sentence edit still matches the guide. An edit that stops matching
// does not leak a root (the line is dropped instead) but silently takes the
// rest of that sentence away from the caller.
func TestHiddenRootEditsMatchTheGuide(t *testing.T) {
	for root, edits := range hiddenRootEdits {
		for _, edit := range edits {
			if !strings.Contains(catalogServerInstructions, edit[0]) {
				t.Errorf("%s edit no longer matches the guide: %q", root, edit[0])
			}
		}
	}
}

func TestGuideWithoutHiddenServerRoots(t *testing.T) {
	text := withoutHiddenServerRoots(catalogServerInstructions, serverSurfaceRoots)
	for _, word := range []string{"gj_config", "gj_security", "gj_runtime", "help:config", "help:security", "help:runtime", "config_recipe", `"config"`, `"security"`, `"runtime"`} {
		if strings.Contains(text, word) {
			t.Errorf("the guide still names %s to a caller who may not know it exists", word)
		}
	}
	for _, kept := range []string{
		"query_catalog(search: \"<user instruction>\") -> query_catalog(id)",
		"gj_watch_event(update) for the watch inbox. Use validate_where_clause",
		"Control-plane GraphQL mutation roots own workflow verbs: gj_workflow and gj_workflow_execution.",
		`| errors | graphql_help(for: "errors") |`,
		`"workflows" | "code" | "errors"`,
		"8. Use execute_saved_query",
		"It runs with the caller's current permissions.",
		"9. Prefer GraphJin control-plane GraphQL mutations for workflow actions",
		"11. Observe results, then return to catalog items when",
	} {
		if !strings.Contains(text, kept) {
			t.Errorf("the guide lost %q", kept)
		}
	}
	if got := withoutHiddenServerRoots(catalogServerInstructions, nil); got != catalogServerInstructions {
		t.Fatal("with nothing hidden the guide must be unchanged")
	}
}

// The HTTP server is shared by every caller, so what it says on connect is
// built for the caller who connects: a normal user is not told the server's
// configuration, security or runtime roots exist; an admin is.
func TestEvaluationInstructionsHideServerRootsFromNonAdmins(t *testing.T) {
	svc, _ := configApprovalService(t)

	user := evaluationSessionAs(t, svc, approvalUserCtx("user_1")).InitializeResult().Instructions
	if !strings.Contains(user, "query_catalog") {
		t.Fatalf("a user got no guide: %q", user)
	}
	for _, root := range serverSurfaceRoots {
		if strings.Contains(user, root) {
			t.Errorf("a user's connect instructions name %s", root)
		}
	}

	admin := evaluationSessionAs(t, svc, configAdminCtx()).InitializeResult().Instructions
	for _, root := range serverSurfaceRoots {
		if !strings.Contains(admin, root) {
			t.Errorf("an admin's connect instructions lost %s", root)
		}
	}
}
