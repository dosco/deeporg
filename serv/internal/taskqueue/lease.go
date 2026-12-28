package taskqueue

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// An open-ended task (a live DB subscription or a cache builder) has no
// completion to acknowledge. It needs a renewable lease with a monotonically
// increasing fence that can also be checked by a publication script.
// Both caller-supplied keys must be in the same Redis Cluster slot.
var acquireLease = redis.NewScript(`
if redis.call("exists", KEYS[1]) ~= 0 then return 0 end
local fence = redis.call("incr", KEYS[2])
redis.call("set", KEYS[1], ARGV[1] .. "|" .. fence, "PX", ARGV[2])
return fence`)

var renewLease = redis.NewScript(`
if redis.call("get", KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("pexpire", KEYS[1], ARGV[2])`)

var releaseLease = redis.NewScript(`
if redis.call("get", KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call("del", KEYS[1])`)

// Acquire returns zero when another instance is already running the task.
func Acquire(ctx context.Context, c redis.Scripter, key, fenceKey, owner string, ttl time.Duration) (int64, error) {
	return acquireLease.Run(ctx, c, []string{key, fenceKey}, owner, ttl.Milliseconds()).Int64()
}

func Renew(ctx context.Context, c redis.Scripter, key, token string, ttl time.Duration) (bool, error) {
	n, err := renewLease.Run(ctx, c, []string{key}, token, ttl.Milliseconds()).Int64()
	return n == 1, err
}

func Release(ctx context.Context, c redis.Scripter, key, token string) error {
	return releaseLease.Run(ctx, c, []string{key}, token).Err()
}
