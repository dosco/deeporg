package provider

import (
	"context"
	"errors"
	"strings"

	core "github.com/dosco/graphjin/core/v4"
	jwt "github.com/golang-jwt/jwt/v5"
)

type Auth0Provider struct {
	*GenericProvider
}

func NewAuth0Provider(config JWTConfig) (*Auth0Provider, error) {
	verifier, err := NewGenericProvider(config)
	if err != nil {
		return nil, err
	}
	return &Auth0Provider{verifier}, nil
}

// Keep the full subject as well as the provider and source user for row rules.
func (p *Auth0Provider) SetContextValues(ctx context.Context, claims jwt.MapClaims) (context.Context, error) {
	sub, err := jwtSubject(claims)
	if err != nil {
		return nil, err
	}
	source, user, composite := strings.Cut(sub, "|")
	if !composite {
		return context.WithValue(ctx, core.UserIDKey, sub), nil
	}
	if strings.TrimSpace(source) == "" || strings.TrimSpace(user) == "" {
		return nil, errors.New("invalid Auth0 subject")
	}
	ctx = context.WithValue(ctx, core.UserIDRawKey, sub)
	ctx = context.WithValue(ctx, core.UserIDProviderKey, source)
	return context.WithValue(ctx, core.UserIDKey, user), nil
}
