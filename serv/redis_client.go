package serv

import (
	"errors"
	"net/url"
	"os"
	"strconv"

	"github.com/redis/go-redis/v9"
)

// Every service component uses the deployment's routing mode. In cluster
// mode the URL may contain a single discovery endpoint.
func openRedisClient(address string) (redis.UniversalClient, error) {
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
		return redis.NewClusterClient(opts), nil
	}
	opts, err := redis.ParseURL(address)
	if err != nil {
		return nil, errors.New("invalid Redis connection URL")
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
