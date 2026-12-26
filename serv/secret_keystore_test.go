package serv

import (
	"testing"
)

func TestPlaintextSecretUpdatePathsDetectsModelSuppliedSecrets(t *testing.T) {
	paths := plaintextSecretUpdatePaths(map[string]any{
		"databases": map[string]any{
			"main": map[string]any{
				"type":              "postgres",
				"connection_string": "postgres://user:secret@example.test/app",
				"password":          "${GJ_DATABASE_PASSWORD}",
			},
			"analytics": map[string]any{
				"type":     "postgres",
				"password": "gjsecret://databases/analytics/password",
			},
		},
		"sources": []any{
			map[string]any{
				"name": "api",
				"kind": "api",
				"specs": map[string]any{
					"stripe": map[string]any{
						"auth": map[string]any{
							"key_value": "sk_live_secret",
							"request": map[string]any{
								"body": map[string]any{"apiKey": "body-secret"},
							},
						},
					},
				},
			},
		},
		"resolvers": []any{
			map[string]any{
				"name": "remote",
				"type": "remote_api",
				"set_headers": []any{
					map[string]any{"name": "X-Api-Key", "value": "secret-header"},
				},
			},
		},
	})
	want := map[string]bool{
		"databases.main.password": true, "databases.analytics.password": true, "databases.main.connection_string": true,
		"sources.api.specs.stripe.auth.key_value":           true,
		"sources.api.specs.stripe.auth.request.body.apiKey": true,
		"resolvers.remote.set_headers.X-Api-Key.value":      true,
	}
	for _, path := range paths {
		if !want[path] {
			t.Fatalf("unexpected plaintext secret path %q in %v", path, paths)
		}
		delete(want, path)
	}
	if len(want) != 0 {
		t.Fatalf("missing plaintext secret paths: %v (got %v)", want, paths)
	}
}
