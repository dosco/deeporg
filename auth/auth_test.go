package auth_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dosco/graphjin/auth/v4"
	"github.com/dosco/graphjin/auth/v4/provider"
	"github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
)

func TestJWTTokenInAuthorizationHeader(t *testing.T) {
	ah, err := auth.JwtHandler(auth.Auth{
		Cookie: "Boo",
		JWT: auth.JWTConfig{
			Secret: "casper",
		},
	})
	assert.NoError(t, err)

	// {
	// 	"sub": "1234567890",
	// 	"name": "John Doe",
	// 	"iat": 1516239022
	//   }
	tok := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkpvaG4gRG9lIiwiaWF0IjoxNTE2MjM5MDIyfQ.VZ01qXI7Whbuj8X3FZw0mLyZT7iMKMCDl_rtzdNpjAg"

	req, err := http.NewRequest(
		http.MethodGet,
		"https://test.com",
		nil)
	assert.NoError(t, err)

	req.Header.Set("Authorization", "Bearer "+tok)

	c, err := ah(nil, req)
	assert.NoError(t, err)

	assert.Equal(t, 1234567890, auth.UserIDInt(c))
	// The token has a `name` claim but no `email`. UserName should pick it
	// up; UserEmail should report empty.
	assert.Equal(t, "John Doe", auth.UserName(c))
	assert.Equal(t, "", auth.UserEmail(c))
}

func TestUnverifiedHeadersCannotEstablishIdentity(t *testing.T) {
	ah, err := auth.NewAuthHandlerFunc(auth.Auth{})
	assert.NoError(t, err)

	req, err := http.NewRequest(http.MethodGet, "https://test.com", nil)
	assert.NoError(t, err)
	req.Header.Set("X-User-ID", "user_1")
	req.Header.Set("X-User-Role", "admin")
	req.Header.Set("X-Account-ID", "451")

	ctx, err := ah(nil, req)
	assert.NoError(t, err)
	assert.Nil(t, ctx.Value(core.UserIDKey))
	assert.Nil(t, ctx.Value(core.IdentityVarsKey))
	assert.Nil(t, ctx.Value(core.UserRoleKey))
	assert.Nil(t, ctx.Value(core.IdentityRolesKey))
}

// TestJWTAttachesEmailAndName verifies that when the JWT contains email and
// name claims, JwtHandler stashes them on the context for audit logging.
func TestJWTAttachesEmailAndName(t *testing.T) {
	const secret = "casper"
	jwtTok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub":   "42",
		"email": "alice@example.com",
		"name":  "Alice",
	})
	signed, err := jwtTok.SignedString([]byte(secret))
	assert.NoError(t, err)

	ah, err := auth.JwtHandler(auth.Auth{JWT: auth.JWTConfig{Secret: secret}})
	assert.NoError(t, err)

	req, err := http.NewRequest(http.MethodGet, "https://test.com", nil)
	assert.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+signed)

	c, err := ah(nil, req)
	assert.NoError(t, err)
	assert.Equal(t, "alice@example.com", auth.UserEmail(c))
	assert.Equal(t, "Alice", auth.UserName(c))
}

func TestJWTProviderClaimChecks(t *testing.T) {
	for _, name := range []string{"generic", "auth0", "firebase", "jwks"} {
		t.Run(name, func(t *testing.T) {
			cfg := auth.JWTConfig{Provider: name, Issuer: "issuer", Audience: "deeporg"}
			switch name {
			case "generic", "auth0":
				cfg.Secret = "test"
			case "jwks":
				cfg.JWKSURL = "https://example.invalid/keys"
			}
			p, err := provider.NewProvider(cfg)
			if err != nil {
				t.Fatal(err)
			}
			claims := jwt.MapClaims{"iss": "issuer", "aud": []any{"other", "deeporg"}, "sub": "login|42"}
			if !p.VerifyAudience(claims) || !p.VerifyIssuer(claims) {
				t.Fatal("rejected valid issuer or audience")
			}
			ctx, err := p.SetContextValues(t.Context(), claims)
			if err != nil {
				t.Fatal(err)
			}
			if name == "auth0" {
				if auth.UserID(ctx) != "42" || ctx.Value(core.UserIDProviderKey) != "login" || ctx.Value(core.UserIDRawKey) != "login|42" {
					t.Fatal("lost Auth0 subject components")
				}
				for _, bad := range []string{"login|", "|42", "login|  "} {
					if _, err := p.SetContextValues(t.Context(), jwt.MapClaims{"sub": bad}); err == nil {
						t.Fatal("accepted invalid Auth0 subject")
					}
				}
			} else if auth.UserID(ctx) != "login|42" {
				t.Fatal("unexpected subject")
			}
			for _, bad := range []jwt.MapClaims{nil, {}, {"iss": "other", "aud": "elsewhere", "sub": ""}, {"sub": "  "}, {"sub": 12}} {
				if p.VerifyIssuer(bad) || p.VerifyAudience(bad) {
					t.Fatal("accepted incorrect or absent issuer or audience")
				}
				if ctx, err := p.SetContextValues(t.Context(), bad); err == nil || auth.IsAuth(ctx) {
					t.Fatal("accepted absent or invalid subject")
				}
			}
		})
	}
}

func TestRemovedAuthSettingsAreRejected(t *testing.T) {
	for _, tc := range []auth.Auth{
		{Type: "none"}, {Type: "header"},
		{Type: "jwt", JWT: auth.JWTConfig{Provider: "unknown", Secret: "fixture"}},
		{Type: "jwt", JWT: auth.JWTConfig{Provider: "other", Secret: "fixture"}},
		{Type: "jwt", JWT: auth.JWTConfig{Secret: "fixture", PubKey: "unused"}},
		{Type: "jwt", JWT: auth.JWTConfig{PubKey: "fixture", PubKeyType: "unknown"}},
	} {
		_, err := auth.NewAuthHandlerFunc(tc)
		assert.Error(t, err)
	}
}

func TestAuthNeverForwardsAnErroredIdentity(t *testing.T) {
	for _, tc := range []struct {
		name     string
		required bool
		err      error
		status   int
	}{
		{"required", true, errors.New("invalid token"), 401},
		{"optional", false, errors.New("invalid token"), 204},
		{"revoked", false, fmt.Errorf("revoked: %w", auth.Err401), 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verify := func(_ http.ResponseWriter, r *http.Request) (context.Context, error) {
				return context.WithValue(r.Context(), core.UserIDKey, "discard-me"), tc.err
			}
			middleware, err := auth.NewAuth(auth.Auth{}, nil, auth.Options{AuthFailBlock: tc.required}, verify)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if auth.IsAuth(r.Context()) {
					t.Fatal("handler received unverified identity")
				}
				w.WriteHeader(204)
			})).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
			assert.Equal(t, tc.status, rec.Code)
		})
	}
}
