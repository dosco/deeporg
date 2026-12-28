package taskqueue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// An open-ended task (a live DB subscription or a cache builder) has no
// completion to acknowledge. It needs a renewable lease with a token that can also
// be checked by a publication script. The fence only increases within
// one Redis history. Never use the counter alone for ownership.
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

// Acquire returns an empty token on contention. A fresh random component
// prevents an old worker from renewing, publishing or releasing a newer
// lease even if Redis loses the counter and the same node wins again.
func Acquire(ctx context.Context, c redis.Scripter, key, fenceKey, owner string, ttl time.Duration) (token string, fence int64, err error) {
	var nonce [16]byte
	rand.Read(nonce[:])
	owner += "|" + hex.EncodeToString(nonce[:])
	fence, err = acquireLease.Run(ctx, c, []string{key, fenceKey}, owner, ttl.Milliseconds()).Int64()
	if err != nil || fence <= 0 {
		return "", 0, err
	}
	return owner + "|" + strconv.FormatInt(fence, 10), fence, nil
}

func Renew(ctx context.Context, c redis.Scripter, key, token string, ttl time.Duration) (bool, error) {
	n, err := renewLease.Run(ctx, c, []string{key}, token, ttl.Milliseconds()).Int64()
	return n == 1, err
}

func Release(ctx context.Context, c redis.Scripter, key, token string) error {
	return releaseLease.Run(ctx, c, []string{key}, token).Err()
}
