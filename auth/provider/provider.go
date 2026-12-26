package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dosco/graphjin/core/v4"

	jwt "github.com/golang-jwt/jwt/v5"
)

// JWTConfig struct contains JWT authentication related config values used by
// the GraphJin service
type JWTConfig struct {
	// An omitted provider uses the locally configured verification key.
	Provider string `jsonschema:"title=JWT Provider,enum=auth0,enum=firebase,enum=jwks,enum=generic"`

	// The secret key used for signing and encrypting the JWT token
	Secret string `jsonschema:"title=JWT Secret Key"`

	// PEM public key supplied by the embedding application.
	PubKey string `mapstructure:"public_key" jsonschema:"title=Public Key"`

	// Public key type can be either ecdsa or rsa.
	PubKeyType string `mapstructure:"public_key_type" jsonschema:"title=Public Key Type,enum=ecdsa,enum=rsa"`

	// Audience value that the JWT token needs to match
	Audience string `mapstructure:"audience" jsonschema:"title=Match Audience Value"`

	// Issuer value that the JWT token needs to match:
	// Example: http://my-domain.auth0.com
	Issuer string `mapstructure:"issuer" jsonschema:"title=Match Issuer Value,example=http://my-domain.auth0.com"`

	// Sets the url of the JWKS endpoint.
	// Example: https://YOUR_DOMAIN/.well-known/jwks.json
	JWKSURL string `mapstructure:"jwks_url" jsonschema:"title=JWKS Endpoint URL,example=https://YOUR_DOMAIN/.well-known/jwks.json"`

	// Sets in minutes interval between refreshes, overriding the adaptive token refreshing
	JWKSRefresh int `mapstructure:"jwks_refresh" jsonschema:"title=JWKS Refresh Timeout (minutes)"`

	// JWKSMinRefresh sets in minutes fallback value when tokens are refreshed, default
	// to 60 minutes
	JWKSMinRefresh int `mapstructure:"jwks_min_refresh" jsonschema:"title=JWKS Minimum Refresh Timeout (minutes)"`
}

// JWTProvider is the interface to define providers for doing JWT
// authentication.
type JWTProvider interface {
	KeyFunc() jwt.Keyfunc
	VerifyAudience(jwt.MapClaims) bool
	VerifyIssuer(jwt.MapClaims) bool
	SetContextValues(context.Context, jwt.MapClaims) (context.Context, error)
}

// NewProvider creates a new JWT provider based on the config values
func NewProvider(config JWTConfig) (JWTProvider, error) {
	switch config.Provider {
	case "auth0":
		return NewAuth0Provider(config)
	case "firebase":
		return NewFirebaseProvider(config)
	case "jwks":
		return NewJWKSProvider(config)
	case "", "generic":
		return NewGenericProvider(config)
	default:
		return nil, fmt.Errorf("unknown JWT provider %q", config.Provider)
	}
}

// Every provider applies the same claim checks after signature verification.
type claimPolicy struct {
	aud    string
	issuer string
}

func (p claimPolicy) VerifyAudience(claims jwt.MapClaims) bool {
	if claims == nil {
		return false
	}
	if p.aud == "" {
		return true
	}
	aud, err := claims.GetAudience()
	return err == nil && slices.Contains(aud, p.aud)
}

func (p claimPolicy) VerifyIssuer(claims jwt.MapClaims) bool {
	if claims == nil {
		return false
	}
	if p.issuer == "" {
		return true
	}
	iss, err := claims.GetIssuer()
	return err == nil && iss == p.issuer
}

func jwtSubject(claims jwt.MapClaims) (string, error) {
	sub, err := claims.GetSubject()
	if err != nil || strings.TrimSpace(sub) == "" {
		return "", errors.New("a non-empty JWT subject is required")
	}
	return sub, nil
}

func (claimPolicy) SetContextValues(ctx context.Context, claims jwt.MapClaims) (context.Context, error) {
	sub, err := jwtSubject(claims)
	if err != nil {
		return nil, err
	}
	return context.WithValue(ctx, core.UserIDKey, sub), nil
}

// getKey returns the key used to verify the JWT token
func getKey(config JWTConfig) (interface{}, error) {
	switch {
	case config.PubKey != "" && config.Secret != "":
		return nil, errors.New("configure one JWT verification key")
	case config.PubKey != "":
		switch config.PubKeyType {
		case "", "ecdsa":
			return jwt.ParseECPublicKeyFromPEM([]byte(config.PubKey))
		case "rsa":
			return jwt.ParseRSAPublicKeyFromPEM([]byte(config.PubKey))
		default:
			return nil, fmt.Errorf("unknown JWT public key type %q", config.PubKeyType)
		}
	case config.Secret != "":
		return []byte(config.Secret), nil
	default:
		return nil, errors.New("undefined key")
	}
}
