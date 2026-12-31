package serv

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/serv/v4/internal/taskqueue"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

// Hardcoded constants for cache behavior
const (
	cachePrefix          = "gj:cache:v2"          // Redis key prefix
	swrWorkers           = 10                     // SWR worker pool size
	compressionThreshold = 1024                   // Only compress > 1KB
	rowLevelThreshold    = 500                    // Switch to table-level above this
	maxResponseSize      = 1 << 20                // 1MB max cacheable response
	redisTimeout         = 100 * time.Millisecond // budget for one Redis round trip
	redisConnectTimeout  = 2 * time.Second        // establish the connection and initialize the cache
	redisRetryInterval   = 30 * time.Second       // Retry interval when Redis unavailable
)

var errRedisInvalidationQueued = errors.New("redis cache invalidation queued for retry")

const (
	respKeyPrefix = "resp:"
	modKeyPrefix  = "mod:"
	cacheFence    = "fenced"
	cacheInitial  = "initial:"
)

type redisDependency struct {
	Ref     core.RowRef `json:"ref"`
	Version string      `json:"version"`
}

// CacheEntry represents a cached response with metadata
type CacheEntry struct {
	Data         []byte            `json:"d"`
	Compressed   bool              `json:"c,omitempty"`
	OriginalSize int               `json:"o,omitempty"`
	FreshUntil   int64             `json:"f"`
	StaleUntil   int64             `json:"s"`
	Dependencies []redisDependency `json:"deps,omitempty"`
}

// RedisCache provides Redis-based response caching with row-level invalidation
type RedisCache struct {
	client       redis.UniversalClient
	scope        string
	conf         CachingConfig
	workerPool   *SWRWorkerPool
	metrics      *CacheMetrics
	available    atomic.Bool
	lastCheck    atomic.Int64
	generation   atomic.Pointer[redisGeneration]
	excludeTable map[string]bool

	pendingMu sync.Mutex
	pending   map[core.RowRef]bool
	retrying  atomic.Bool
	stopOnce  sync.Once
	wake      chan struct{}
	stop      chan struct{}
	done      chan struct{}

	// OpenTelemetry metric instruments
	otelHitCounter          metric.Int64Counter
	otelMissCounter         metric.Int64Counter
	otelInvalidationCounter metric.Int64Counter
	otelErrorCounter        metric.Int64Counter
	otelSWRRefreshCounter   metric.Int64Counter
	otelBytesCachedGauge    metric.Int64UpDownCounter
	otelBytesSavedGauge     metric.Int64UpDownCounter
}

// NewRedisCache creates a new Redis cache instance
func NewRedisCache(redisURL string, conf CachingConfig) (*RedisCache, error) {
	client, err := openRedisClientWithTimeout(redisURL, redisConnectTimeout)
	if err != nil {
		return nil, fmt.Errorf("invalid redis URL: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), redisConnectTimeout)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis connection failed: %w", err)
	}

	rc := &RedisCache{
		client:       client,
		conf:         conf,
		metrics:      &CacheMetrics{},
		excludeTable: make(map[string]bool),
		pending:      make(map[core.RowRef]bool),
		wake:         make(chan struct{}, 1),
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
	}
	if queue := os.Getenv("DEEPORG_TASK_QUEUE"); queue != "" {
		rc.scope = hashString(queue)[:16] + ":"
	}
	if _, err := rc.fillGeneration(ctx, false); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis cache generation: %w", err)
	}
	rc.available.Store(true)

	// Build exclude table lookup
	for _, t := range conf.ExcludeTables {
		t = strings.TrimSpace(t)
		if t != "" {
			rc.excludeTable[t] = true
		}
	}

	// Initialize OpenTelemetry metrics
	meter := otel.Meter("graphjin.com/cache")

	rc.otelHitCounter, _ = meter.Int64Counter("graphjin.cache.hits",
		metric.WithDescription("Number of cache hits"))
	rc.otelMissCounter, _ = meter.Int64Counter("graphjin.cache.misses",
		metric.WithDescription("Number of cache misses"))
	rc.otelInvalidationCounter, _ = meter.Int64Counter("graphjin.cache.invalidations",
		metric.WithDescription("Number of cache invalidations"))
	rc.otelErrorCounter, _ = meter.Int64Counter("graphjin.cache.errors",
		metric.WithDescription("Number of cache errors"))
	rc.otelSWRRefreshCounter, _ = meter.Int64Counter("graphjin.cache.swr_refreshes",
		metric.WithDescription("Number of SWR background refreshes"))
	rc.otelBytesCachedGauge, _ = meter.Int64UpDownCounter("graphjin.cache.bytes_cached",
		metric.WithDescription("Total bytes stored in cache"))
	rc.otelBytesSavedGauge, _ = meter.Int64UpDownCounter("graphjin.cache.bytes_saved",
		metric.WithDescription("Bytes saved via compression"))

	// Initialize SWR worker pool when fresh TTL is set and shorter than hard TTL.
	if conf.FreshTTL > 0 && conf.TTL > conf.FreshTTL {
		rc.workerPool = NewSWRWorkerPool(swrWorkers, rc)
	}

	go rc.retryInvalidations()
	return rc, nil
}

// Key building methods
func (c *RedisCache) respKey(hash string) string {
	return cachePrefix + ":" + c.scope + respKeyPrefix + hash
}

func (c *RedisCache) depModKey(ref core.RowRef) string {
	return cachePrefix + ":" + c.scope + modKeyPrefix + ref.DependencyKey()
}

// The query closure stays with the requesting replica. Only the expiring
// owner token is shared. A stale hit after a crash can claim a new refresh.
// A per-response fence counter would outlive the cache entry indefinitely.
func (c *RedisCache) claimRefresh(key string) (current func() bool, release func()) {
	const ttl = time.Minute
	lease, token := cachePrefix+":"+c.scope+"refresh:"+key, taskRandomHex()
	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()
	if ok, err := c.client.SetNX(ctx, lease, token, ttl).Result(); err != nil || !ok {
		return nil, nil
	}
	release = func() {
		ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
		defer cancel()
		_ = taskqueue.Release(ctx, c.client, lease, token)
	}
	// Another replica could have refreshed or invalidated this response
	// while the job waited for a worker slot.
	raw, err := c.client.Get(ctx, c.respKey(key)).Bytes()
	var times struct {
		Fresh int64 `json:"f"`
		Stale int64 `json:"s"`
	}
	now := time.Now().Unix()
	if err != nil || json.Unmarshal(raw, &times) != nil || now < times.Fresh || now >= times.Stale {
		release()
		return nil, nil
	}
	return func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
		defer cancel()
		ok, err := taskqueue.Renew(ctx, c.client, lease, token, ttl)
		return err == nil && ok
	}, release
}

// Get retrieves a cached response
// Returns (data, isStale, found)
func (c *RedisCache) Get(ctx context.Context, key string) ([]byte, bool, bool) {
	if !c.isAvailable() {
		c.maybeRetryConnection()
		return nil, false, false
	}

	// Read the response, then validate its dependencies.
	ctx, cancel := context.WithTimeout(ctx, 2*redisTimeout)
	defer cancel()

	data, err := c.client.Get(ctx, c.respKey(key)).Bytes()
	if err == redis.Nil {
		c.recordMiss(ctx)
		return nil, false, false
	}
	if err != nil {
		c.handleError(err)
		c.recordMiss(ctx)
		return nil, false, false
	}

	var entry CacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		c.recordMiss(ctx)
		return nil, false, false
	}

	now := time.Now().Unix()

	// Expired (past hard TTL)
	if now >= entry.StaleUntil {
		c.recordMiss(ctx)
		return nil, false, false
	}

	if !c.dependenciesCurrent(ctx, entry.Dependencies) {
		c.recordMiss(ctx)
		return nil, false, false
	}

	// Decompress if needed
	respData := entry.Data
	if entry.Compressed {
		var err error
		respData, err = decompress(entry.Data)
		if err != nil {
			c.recordError(ctx)
			return nil, false, false
		}
	}

	c.recordHit(ctx)

	// Check if stale (past soft TTL but before hard TTL)
	isStale := now >= entry.FreshUntil
	return respData, isStale, true
}

// Set stores a response with row-level indices
func (c *RedisCache) Set(
	ctx context.Context,
	key string,
	data []byte,
	refs []core.RowRef,
	queryStartTime time.Time,
) error {
	return c.SetWithOptions(ctx, key, data, refs, queryStartTime, core.CacheEntryOptions{})
}

// SetWithOptions stores a response with dependency indices and per-entry TTL caps.
func (c *RedisCache) SetWithOptions(
	ctx context.Context,
	key string,
	data []byte,
	refs []core.RowRef,
	queryStartTime time.Time,
	opts core.CacheEntryOptions,
) error {
	if !c.isAvailable() {
		return nil
	}

	if len(c.filterExcludedTables(refs)) != len(refs) {
		return nil
	}
	ttl, freshTTL, ok := cacheEntryTTLs(c.conf, opts)
	if !ok {
		return nil
	}
	// A read that outlived the invalidation history cannot safely seed it again.
	if len(refs) != 0 && time.Since(queryStartTime) >= time.Duration(c.conf.TTL)*time.Second {
		return nil
	}
	// Read dependency versions, check the generation, then write the response.
	ctx, cancel := context.WithTimeout(ctx, 3*redisTimeout)
	defer cancel()
	deps, err := c.dependenciesForFill(ctx, refs, queryStartTime, ttl)
	if err != nil || (len(refs) != 0 && deps == nil) {
		if err != nil {
			c.handleError(err)
			c.recordError(ctx)
		}
		return err
	}
	now := time.Now()

	// Compress if beneficial
	compressed := false
	originalSize := len(data)

	if len(data) > compressionThreshold {
		compData, err := compress(data)
		if err == nil && len(compData) < len(data) {
			saved := int64(len(data) - len(compData))
			c.metrics.BytesSaved.Add(saved)
			if c.otelBytesSavedGauge != nil {
				c.otelBytesSavedGauge.Add(ctx, saved)
			}
			data = compData
			compressed = true
		}
	}

	entry := CacheEntry{
		Data:         data,
		Compressed:   compressed,
		OriginalSize: originalSize,
		FreshUntil:   now.Add(freshTTL).Unix(),
		StaleUntil:   now.Add(ttl).Unix(),
		Dependencies: deps,
	}

	entryJSON, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	err = c.client.Set(ctx, c.respKey(key), entryJSON, ttl).Err()
	if err != nil {
		c.handleError(err)
		c.recordError(ctx)
		return err
	}

	cached := int64(len(entryJSON))
	c.metrics.BytesCached.Add(cached)
	if c.otelBytesCachedGauge != nil {
		c.otelBytesCachedGauge.Add(ctx, cached)
	}
	return nil
}

// A cache fill may learn its table dependencies only after its source read.
// Rotate this scope-wide marker before publishing any individual invalidation.
// Checking it after capturing dependency versions covers missing/evicted keys.
// Hits still validate only their own dependencies.
const redisFillGeneration = `
local current = redis.call('GET', KEYS[1])
if not current or ARGV[1] == 'rotate' then
  current = ARGV[2]
  redis.call('SET', KEYS[1], current, 'PX', ARGV[3])
end
return current
`

type redisFillKey struct{}

type redisGeneration struct {
	token    string
	observed time.Time // local time this client received the marker
}

func (c *RedisCache) fillGeneration(ctx context.Context, rotate bool) (*redisGeneration, error) {
	mode := "read"
	if rotate {
		mode = "rotate"
	}
	token, err := c.client.Eval(ctx, redisFillGeneration, []string{cachePrefix + ":" + c.scope + "fill-generation"}, mode, taskRandomHex(), max(1, int64(c.conf.TTL)*1000)).Text()
	if err != nil {
		return nil, err
	}
	current := c.generation.Load()
	if current == nil || current.token != token {
		current = &redisGeneration{token: token, observed: time.Now()}
		c.generation.Store(current)
	}
	return current, nil
}

func (c *RedisCache) BeginCacheFill(ctx context.Context) context.Context {
	// Empty on failure so the source can still answer without admitting a fill.
	if !c.isAvailable() {
		return context.WithValue(ctx, redisFillKey{}, "")
	}
	bounded, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	generation, err := c.fillGeneration(bounded, false)
	if err != nil {
		return context.WithValue(ctx, redisFillKey{}, "")
	}
	return context.WithValue(ctx, redisFillKey{}, generation.token)
}

// The version lives at least as long as every entry referencing it. A cache
// fill that races an invalidation can store only the old version. A subsequent
// hit validates the dependency versions before returning the value.
const redisCacheVersion = `
local current = redis.call('GET', KEYS[1])
local ttl = tonumber(ARGV[2])
if current == 'fenced' or ARGV[1] == 'fenced' then
  if not current or current ~= 'fenced' then
    redis.call('SET', KEYS[1], 'fenced')
  end
  return 'fenced'
end
if current then
  ttl = math.max(ttl, redis.call('PTTL', KEYS[1]))
end
local initialize = string.sub(ARGV[1], 1, 8) == 'initial:'
if not current or not initialize then
  current = ARGV[1]
  redis.call('SET', KEYS[1], current, 'PX', ttl)
else
  redis.call('PEXPIRE', KEYS[1], ttl)
end
return current
`

func (c *RedisCache) dependenciesForFill(ctx context.Context, refs []core.RowRef, start time.Time, ttl time.Duration) ([]redisDependency, error) {
	index := cacheIndexRefs(refs, len(refs) <= rowLevelThreshold)
	if len(index) == 0 {
		return nil, nil
	}
	pipe := c.client.Pipeline()
	cmds := make([]*redis.Cmd, len(index))
	// An evicted or expired dependency must never give a fresh fill the
	// same initial version as an older entry that Redis still has.
	initialVersion := cacheInitial + taskRandomHex()
	for i, ref := range index {
		cmds[i] = pipe.Eval(ctx, redisCacheVersion, []string{c.depModKey(ref)}, initialVersion, max(1, ttl.Milliseconds()))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	deps := make([]redisDependency, 0, len(index))
	for i, cmd := range cmds {
		version, err := cmd.Text()
		if err != nil {
			return nil, err
		}
		if version == cacheFence {
			return nil, nil
		}
		deps = append(deps, redisDependency{Ref: index[i], Version: version})
	}
	current, err := c.fillGeneration(ctx, false)
	if err != nil {
		return nil, err
	}
	if before, ok := ctx.Value(redisFillKey{}).(string); ok {
		if before != current.token {
			return nil, nil
		}
	} else if time.Since(start) < 0 || start.Before(current.observed) {
		// A direct Set has no pre-read token. Admit it only if this client
		// already knew the current generation when the source read began.
		return nil, nil
	}
	return deps, nil
}

func (c *RedisCache) dependenciesCurrent(ctx context.Context, deps []redisDependency) bool {
	if len(deps) == 0 {
		return true
	}
	pipe := c.client.Pipeline()
	cmds := make([]*redis.StringCmd, len(deps))
	for i, dep := range deps {
		if refExcludedByConfig(c.excludeTable, dep.Ref) {
			return false
		}
		cmds[i] = pipe.Get(ctx, c.depModKey(dep.Ref))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		if err != redis.Nil {
			c.handleError(err)
		}
		return false
	}
	for i, cmd := range cmds {
		if got, err := cmd.Result(); err != nil || got != deps[i].Version {
			return false
		}
	}
	return true
}

func (c *RedisCache) InvalidateRows(ctx context.Context, refs []core.RowRef) error {
	return c.updateDependencies(ctx, refs, false)
}

func (c *RedisCache) FenceCacheRefs(ctx context.Context, refs []core.RowRef) error {
	return c.updateDependencies(ctx, refs, true)
}

func (c *RedisCache) InvalidateTables(ctx context.Context, tables []string) error {
	refs := make([]core.RowRef, 0, len(tables))
	for _, table := range tables {
		if table = strings.TrimSpace(table); table != "" {
			refs = append(refs, core.DBTableRef("", table))
		}
	}
	return c.InvalidateRows(ctx, refs)
}

func (c *RedisCache) updateDependencies(ctx context.Context, refs []core.RowRef, fenced bool) error {
	refs = cacheIndexRefs(c.filterExcludedTables(refs), true)
	if len(refs) == 0 {
		return nil
	}
	updates := make(map[core.RowRef]bool, len(refs))
	for _, ref := range refs {
		updates[ref] = fenced
	}
	var publishErr error
	if c.isAvailable() {
		if err := c.publishDependencies(ctx, updates); err == nil {
			return nil
		} else {
			publishErr = err
			c.handleError(err)
			c.recordError(ctx)
		}
	}
	c.pendingMu.Lock()
	c.retrying.Store(true)
	for ref, fence := range updates {
		c.pending[ref] = c.pending[ref] || fence
	}
	c.pendingMu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return errors.Join(errRedisInvalidationQueued, publishErr)
}

func (c *RedisCache) publishDependencies(ctx context.Context, updates map[core.RowRef]bool) error {
	ctx, cancel := context.WithTimeout(ctx, 2*redisTimeout)
	defer cancel()
	// Every publication gets a fresh Redis generation. Dependency versions
	// only need equality, including across clock skew or an evicted key.
	generation, err := c.fillGeneration(ctx, true)
	if err != nil {
		return err
	}
	pipe := c.client.Pipeline()
	ttl := max(1, int64(c.conf.TTL)*1000)
	for ref, fence := range updates {
		value := generation.token
		if fence {
			value = cacheFence
		}
		pipe.Eval(ctx, redisCacheVersion, []string{c.depModKey(ref)}, value, ttl)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	c.recordInvalidation(ctx, int64(len(updates)))
	return nil
}

func (c *RedisCache) retryInvalidations() {
	defer close(c.done)
	for {
		select {
		case <-c.stop:
			return
		case <-c.wake:
		}
		for {
			c.pendingMu.Lock()
			batch := c.pending
			c.pending = make(map[core.RowRef]bool)
			if len(batch) == 0 {
				c.retrying.Store(false)
				c.available.Store(true)
			}
			c.pendingMu.Unlock()
			if len(batch) == 0 {
				break
			}
			if err := c.publishDependencies(context.Background(), batch); err == nil {
				continue
			}
			c.pendingMu.Lock()
			for ref, fence := range batch {
				c.pending[ref] = c.pending[ref] || fence
			}
			c.pendingMu.Unlock()
			select {
			case <-c.stop:
				return
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
}

// filterExcludedTables removes refs excluded by table or source-aware keys.
func (c *RedisCache) filterExcludedTables(refs []core.RowRef) []core.RowRef {
	if len(c.excludeTable) == 0 {
		return refs
	}

	filtered := make([]core.RowRef, 0, len(refs))
	for _, ref := range refs {
		if !refExcludedByConfig(c.excludeTable, ref) {
			filtered = append(filtered, ref)
		}
	}
	return filtered
}

// Availability management
func (c *RedisCache) isAvailable() bool {
	return c.available.Load() && !c.retrying.Load()
}

func (c *RedisCache) handleError(err error) {
	// go-redis applies the request deadline to the socket. An in-flight
	// read can return os.ErrDeadlineExceeded before the context fires.
	// Keep the next caller eligible. Failed invalidations still queue for retry.
	if err == nil || errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return
	}
	c.available.Store(false)
	c.lastCheck.Store(time.Now().Unix())
}

func (c *RedisCache) maybeRetryConnection() {
	if c.isAvailable() || c.retrying.Load() {
		return
	}

	lastCheck := c.lastCheck.Load()
	if time.Now().Unix()-lastCheck < int64(redisRetryInterval.Seconds()) {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), redisTimeout)
	defer cancel()

	if err := c.client.Ping(ctx).Err(); err == nil {
		c.available.Store(true)
	}
	c.lastCheck.Store(time.Now().Unix())
}

// Metric recording helpers (record both internal metrics and OTel metrics)
func (c *RedisCache) recordHit(ctx context.Context) {
	c.metrics.Hits.Add(1)
	if c.otelHitCounter != nil {
		c.otelHitCounter.Add(ctx, 1)
	}
}

func (c *RedisCache) recordMiss(ctx context.Context) {
	c.metrics.Misses.Add(1)
	if c.otelMissCounter != nil {
		c.otelMissCounter.Add(ctx, 1)
	}
}

func (c *RedisCache) recordError(ctx context.Context) {
	c.metrics.Errors.Add(1)
	if c.otelErrorCounter != nil {
		c.otelErrorCounter.Add(ctx, 1)
	}
}

func (c *RedisCache) recordInvalidation(ctx context.Context, count int64) {
	c.metrics.Invalidations.Add(count)
	if c.otelInvalidationCounter != nil {
		c.otelInvalidationCounter.Add(ctx, count)
	}
}

func (c *RedisCache) recordSWRRefresh(ctx context.Context) {
	c.metrics.SWRRefreshes.Add(1)
	if c.otelSWRRefreshCounter != nil {
		c.otelSWRRefreshCounter.Add(ctx, 1)
	}
}

// Metrics returns the cache metrics
func (c *RedisCache) Metrics() *CacheMetrics {
	return c.metrics
}

// Close closes the Redis connection and worker pool
func (c *RedisCache) Close() error {
	c.stopOnce.Do(func() { close(c.stop) })
	<-c.done
	if c.workerPool != nil {
		c.workerPool.Shutdown()
	}
	return c.client.Close()
}

// Compression helpers using gzip
func compress(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decompress(data []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close() //nolint:errcheck
	return io.ReadAll(r)
}

// SubmitRefresh enqueues a stale-while-revalidate refresh on the worker pool.
// Returns false if SWR is disabled, the pool is full, or the cache is unavailable.
func (c *RedisCache) SubmitRefresh(key string, fn core.RefreshFn) bool {
	if c.workerPool == nil || !c.isAvailable() {
		return false
	}
	return c.workerPool.TrySubmit(key, fn)
}

// SubmitRefreshWithOptions enqueues an option-aware stale-while-revalidate refresh.
func (c *RedisCache) SubmitRefreshWithOptions(key string, fn core.RefreshFnWithOptions) bool {
	if c.workerPool == nil || !c.isAvailable() {
		return false
	}
	return c.workerPool.TrySubmitWithOptions(key, fn)
}

// CacheMetrics tracks cache performance
type CacheMetrics struct {
	Hits          atomic.Int64
	Misses        atomic.Int64
	Invalidations atomic.Int64
	BytesCached   atomic.Int64
	BytesSaved    atomic.Int64 // Compression savings
	Errors        atomic.Int64
	SWRRefreshes  atomic.Int64
}

// Snapshot returns a point-in-time snapshot of metrics
func (m *CacheMetrics) Snapshot() map[string]int64 {
	return map[string]int64{
		"hits":          m.Hits.Load(),
		"misses":        m.Misses.Load(),
		"invalidations": m.Invalidations.Load(),
		"bytes_cached":  m.BytesCached.Load(),
		"bytes_saved":   m.BytesSaved.Load(),
		"errors":        m.Errors.Load(),
		"swr_refreshes": m.SWRRefreshes.Load(),
	}
}

// HitRate returns the cache hit rate (0.0 to 1.0)
func (m *CacheMetrics) HitRate() float64 {
	hits := m.Hits.Load()
	total := hits + m.Misses.Load()
	if total == 0 {
		return 0
	}
	return float64(hits) / float64(total)
}
