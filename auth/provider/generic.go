package provider

import (
	"crypto/ecdsa"
	"crypto/rsa"
	"fmt"

	jwt "github.com/golang-jwt/jwt/v5"
)

type GenericProvider struct {
	key interface{}
	claimPolicy
}

// NewGenericProvider creates a new generic JWT provider
func NewGenericProvider(config JWTConfig) (*GenericProvider, error) {
	key, err := getKey(config)
	if err != nil {
		return nil, err
	}
	return &GenericProvider{
		key:         key,
		claimPolicy: claimPolicy{aud: config.Audience, issuer: config.Issuer},
	}, nil
}

// KeyFunc returns a function that returns the key used to verify the JWT token
func (p *GenericProvider) KeyFunc() jwt.Keyfunc {
	return func(token *jwt.Token) (interface{}, error) {
		switch p.key.(type) {
		case []byte:
			if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
			}
		case *rsa.PublicKey:
			if _, ok := token.Method.(*jwt.SigningMethodRSA); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
			}
		case *ecdsa.PublicKey:
			if _, ok := token.Method.(*jwt.SigningMethodECDSA); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
			}
		default:
			return nil, fmt.Errorf("unsupported key type")
		}
		return p.key, nil
	}
}
