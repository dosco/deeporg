package provider

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/lestrrat-go/jwx/jwk"
)

type keychainCache struct {
	jwksURL     string
	keyCache    *jwk.AutoRefresh // local in-memory cache to store keys
	lastRefresh int64
	semaphore   int32
}

// newKeychainCache creates a new KeychainCache
func newKeychainCache(jwksURL string, refreshInterval, minRefreshInterval int) *keychainCache {
	ar := jwk.NewAutoRefresh(context.Background())
	if refreshInterval > 0 {
		ar.Configure(jwksURL, jwk.WithRefreshInterval(time.Duration(refreshInterval)*time.Minute))
	} else if minRefreshInterval > 0 {
		ar.Configure(jwksURL, jwk.WithMinRefreshInterval(time.Duration(minRefreshInterval)*time.Minute))
	} else {
		ar.Configure(jwksURL)
	}
	return &keychainCache{
		jwksURL:  jwksURL,
		keyCache: ar,
	}
}

// getKey returns the key from the cache
func (k *keychainCache) getKey(kid string) (interface{}, error) {
	set, err := k.keyCache.Fetch(context.TODO(), k.jwksURL)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch jwks: %w", err)
	}
	if key, found := set.LookupKeyID(kid); found {
		var rawkey interface{}
		err := key.Raw(&rawkey)
		if err != nil {
			return nil, fmt.Errorf("failed to create key: %w", err)
		}
		return rawkey, nil
	}

	now := time.Now().UTC()
	t := atomic.LoadInt64(&k.lastRefresh)
	last := time.Unix(t, 0).UTC()
	elapsed := now.Sub(last)
	// only 1 refresh per minute, may be this has to be a config param
	if elapsed > time.Duration(time.Minute*1) {
		s := atomic.CompareAndSwapInt32(&k.semaphore, 0, 1)
		if s {
			// try to refresh
			defer atomic.StoreInt32(&k.semaphore, 0)
			set, err = k.keyCache.Refresh(context.TODO(), k.jwksURL)
			if err != nil {
				return nil, fmt.Errorf("failed to refresh jwks: %w", err)
			}
			atomic.StoreInt64(&k.lastRefresh, now.Unix())
		} else {
			// retry to fetch
			set, err = k.keyCache.Fetch(context.TODO(), k.jwksURL)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch jwks: %w", err)
			}
		}
		if key, found := set.LookupKeyID(kid); found {
			var rawkey interface{}
			err := key.Raw(&rawkey)
			if err != nil {
				return nil, fmt.Errorf("failed to create key: %w", err)
			}
			return rawkey, nil
		}
	}

	return nil, errors.New("key not found")
}

type JWKSProvider struct {
	claimPolicy
	cache *keychainCache
}

// NewJWKSProvider creates a new JWKSProvider
func NewJWKSProvider(config JWTConfig) (*JWKSProvider, error) {
	if config.JWKSURL == "" {
		return nil, errors.New("undefined JWKSURL")
	}
	return &JWKSProvider{
		claimPolicy: claimPolicy{aud: config.Audience, issuer: config.Issuer},
		cache:       newKeychainCache(config.JWKSURL, config.JWKSRefresh, config.JWKSMinRefresh),
	}, nil
}

// KeyFunc returns a function that returns the key used to verify the JWT token
func (p *JWKSProvider) KeyFunc() jwt.Keyfunc {
	return func(token *jwt.Token) (interface{}, error) {
		if token == nil {
			return nil, errors.New("null token")
		}
		if token.Header == nil {
			return nil, errors.New("null token header")
		}
		if _, ok := token.Method.(*jwt.SigningMethodRSA); !ok {
			if _, ok := token.Method.(*jwt.SigningMethodECDSA); !ok {
				return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
			}
		}
		kid, found := token.Header["kid"].(string)
		if !found {
			return nil, errors.New("kid not found")
		}
		key, err := p.cache.getKey(kid)
		if err != nil {
			return nil, err
		}
		if key == nil {
			return nil, errors.New("key not found")
		}
		return key, nil
	}
}
