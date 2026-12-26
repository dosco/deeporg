// Package auth provides an API to use GraphJin serv auth handles with your own application. Works with routers like chi and http mux.
// For detailed documentation visit https://deeporg.io
//
// Configure the provider from the embedding application and pass its
// verified handler to the router.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/dosco/graphjin/core/v4"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/dosco/graphjin/auth/v4/provider"
)

type JWTConfig = provider.JWTConfig

// Auth struct contains authentication related config values used by the GraphJin service
type Auth struct {
	Type string `jsonschema:"title=Type,enum=jwt"`

	// The name of the cookie that holds the authentication token
	Cookie string `jsonschema:"title=Cookie Name"`

	JWT JWTConfig
}

type HandlerFunc func(w http.ResponseWriter, r *http.Request) (context.Context, error)

// authCtxKey is a private context-key type used to stash optional identity
// claims (email, name) on the request context for audit logging. Read-back
// is via UserEmail / UserName below.
type authCtxKey int

const (
	userEmailKey authCtxKey = iota
	userNameKey
	userClaimsKey
)

// UserEmail returns the verified email claim attached to ctx by JwtHandler,
// or "" if absent.
func UserEmail(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(userEmailKey).(string)
	return v
}

// UserName returns the verified name claim attached to ctx by JwtHandler,
// or "" if absent.
func UserName(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(userNameKey).(string)
	return v
}

// UserClaims returns a shallow copy of verified JWT claims attached to ctx by
// JwtHandler. Raw tokens are never stored here.
func UserClaims(ctx context.Context) map[string]interface{} {
	if ctx == nil {
		return nil
	}
	claims, _ := ctx.Value(userClaimsKey).(map[string]interface{})
	if claims == nil {
		return nil
	}
	out := make(map[string]interface{}, len(claims))
	for k, v := range claims {
		out[k] = v
	}
	return out
}

type Options struct {
	// Require a verified user for this route.
	AuthFailBlock bool
}

// NewAuthHandlerFunc builds the configured verifier. An embedded router
// without a provider can supply a verified context itself.
func NewAuthHandlerFunc(ac Auth) (HandlerFunc, error) {
	switch ac.Type {
	case "jwt":
		return JwtHandler(ac)
	case "":
		return func(_ http.ResponseWriter, r *http.Request) (context.Context, error) { return r.Context(), nil }, nil
	default:
		return nil, fmt.Errorf("auth: unknown auth type: %s", ac.Type)
	}
}

// NewAuth applies the same verifier to every request, including streaming requests.
func NewAuth(ac Auth, log *zap.Logger, opt Options, hFn ...HandlerFunc) (
	func(next http.Handler) http.Handler, error,
) {
	var err error
	var h HandlerFunc

	if len(hFn) != 0 && hFn[0] != nil {
		h = hFn[0]
	} else {
		h, err = NewAuthHandlerFunc(ac)
		if err != nil {
			return nil, err
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := h(w, r)
			if errors.Is(err, Err401) || (opt.AuthFailBlock && (err != nil || !IsAuth(c))) {
				http.Error(w, "401 unauthorized", http.StatusUnauthorized)
				return
			}
			// Optional public routes may still serve the original request.
			// Never forward a partial identity returned together with an error.
			if err != nil {
				c = nil
			} else if c != nil && log != nil {
				logAuthAudit(log, c, ac.Type, r)
			}

			if c != nil {
				next.ServeHTTP(w, r.WithContext(c))
			} else {
				next.ServeHTTP(w, r)
			}
		})
	}, nil
}

var Err401 = errors.New("401 unauthorized")

// logAuthAudit emits one structured log line per authenticated request,
// recording the verified identity claims so audit trails can answer "who
// called this endpoint." Only fields that were actually present on the JWT
// are emitted — never invent or leak missing claims.
func logAuthAudit(log *zap.Logger, ctx context.Context, authType string, r *http.Request) {
	uid := UserID(ctx)
	email := UserEmail(ctx)
	name := UserName(ctx)
	if uid == nil && email == "" && name == "" {
		return
	}
	fields := []zapcore.Field{
		zap.String("auth_type", authType),
		zap.String("method", r.Method),
		zap.String("path", r.URL.Path),
	}
	if uid != nil {
		fields = append(fields, zap.Any("user_id", uid))
	}
	if email != "" {
		fields = append(fields, zap.String("email", email))
	}
	if name != "" {
		fields = append(fields, zap.String("name", name))
	}
	log.Info("auth.request", fields...)
}

// IsAuth returns true if the context contains a user ID
func IsAuth(c context.Context) bool {
	return c != nil && c.Value(core.UserIDKey) != nil
}

// UserID returns the user ID from the context
func UserID(c context.Context) interface{} {
	return c.Value(core.UserIDKey)
}

// UserIDInt returns the user ID from the context as an int
func UserIDInt(c context.Context) int {
	v, ok := UserID(c).(string)
	if !ok {
		return -1
	}
	if v, err := strconv.Atoi(v); err == nil {
		return v
	}
	return -1
}
