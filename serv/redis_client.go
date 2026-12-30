package serv

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Every service component uses the deployment's routing mode. In cluster
// mode the URL may contain a single discovery endpoint.
func openRedisClient(address string) (redis.UniversalClient, error) {
	return openRedisClientWithTimeout(address, 0)
}

// cacheTimeout enables the response cache's connection and retry policy.
// Ambiguous cache writes must be retried by publishDependencies with a fresh
// generation. A transport replay could reinstate an older dependency version.
func openRedisClientWithTimeout(address string, cacheTimeout time.Duration) (redis.UniversalClient, error) {
	cluster := false
	if v := os.Getenv("DEEPORG_REDIS_CLUSTER"); v != "" {
		var err error
		cluster, err = strconv.ParseBool(v)
		if err != nil {
			return nil, errors.New("invalid DEEPORG_REDIS_CLUSTER value")
		}
	}
	if cluster {
		u, err := url.Parse(address)
		if err != nil || (u.Path != "" && u.Path != "/" && u.Path != "/0") {
			return nil, errors.New("Redis Cluster requires a database 0 connection URL")
		}
		opts, err := redis.ParseClusterURL(address)
		if err != nil {
			return nil, errors.New("invalid Redis Cluster connection URL")
		}
		if opts.ReadOnly || opts.RouteRandomly || opts.RouteByLatency {
			return nil, errors.New("DeepORG Redis coordination requires primary reads")
		}
		if cacheTimeout > 0 {
			opts.ContextTimeoutEnabled = true
			opts.DialTimeout = cacheTimeout
			opts.MaxRetries = -1
			// The cluster client can also resend a pipeline after a read error.
			// MOVED refreshes its slot map for the next cache attempt.
			opts.MaxRedirects = -1
		}
		return redis.NewClusterClient(opts), nil
	}
	opts, err := redis.ParseURL(address)
	if err != nil {
		return nil, errors.New("invalid Redis connection URL")
	}
	if cacheTimeout > 0 {
		opts.ContextTimeoutEnabled = true
		opts.DialTimeout = cacheTimeout
		opts.MaxRetries = -1
	}
	return redis.NewClient(opts), nil
}

// Coordinators perform multi-key scripts within one installation scope.
// Preserve keys already in use on standalone Redis during upgrades.
func redisCoordinationPrefix(client redis.UniversalClient, prefix string) string {
	if _, clustered := client.(*redis.ClusterClient); clustered {
		return "{" + prefix + "}"
	}
	return prefix
}

func coordinationURL(c *Config) string {
	if c.Redis.URL != "" {
		return c.Redis.URL
	}
	return taskQueueURL(c)
}
