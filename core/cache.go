package core

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
)

type dataCacheBypassKey struct{}

// WithoutDataCache runs queries against their sources without looking up or
// filling result caches. Mutations still invalidate affected entries.
func WithoutDataCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, dataCacheBypassKey{}, true)
}

// DataCacheBypassed reports whether the context requests source reads.
func DataCacheBypassed(ctx context.Context) bool {
	return ctx.Value(dataCacheBypassKey{}) != nil
}

type cacheTransactionKey struct{}

var cacheTransactions sync.Map // *sql.Tx -> *cacheTransaction, held until its owner finishes

type cacheTransaction struct {
	tx       *sql.Tx
	mu       sync.Mutex
	writes   []func(context.Context)
	onCommit []func()
}

// RunCacheTransaction runs work with an existing transaction and owns its
// commit or rollback. Pass ctx from run to GraphJin and the same tx in
// RequestConfig. Cache invalidation follows commit, including an ambiguous
// commit error. For SQLite, use RunSQLiteTransaction to retain the physical
// connection for cleanup if Commit fails. An existing Tx alone cannot do so.
func RunCacheTransaction(ctx context.Context, tx *sql.Tx, run func(context.Context) error) error {
	t := ownedTransaction{tx: tx}
	_, err := t.runCached(ctx, run, true)
	return err
}

// RollbackCacheTransaction runs previews in a transaction that always rolls back.
func RollbackCacheTransaction(ctx context.Context, tx *sql.Tx, run func(context.Context) error) error {
	t := ownedTransaction{tx: tx}
	return t.runPreview(ctx, run)
}

func (t *ownedTransaction) runPreview(ctx context.Context, run func(context.Context) error) error {
	_, err := t.runCached(ctx, run, false)
	return err
}

func (t *ownedTransaction) runWrite(ctx context.Context, run func(context.Context, *sql.Tx) error) (bool, error) {
	return t.runCached(ctx, func(c context.Context) error { return run(c, t.tx) }, true)
}

func (t *ownedTransaction) runCached(ctx context.Context, run func(context.Context) error, commit bool) (bool, error) {
	tx := t.tx
	if tx == nil {
		return false, errors.New("cache transaction requires a SQL transaction")
	}
	pending := &cacheTransaction{tx: tx}
	if _, exists := cacheTransactions.LoadOrStore(tx, pending); exists {
		return false, errors.New("cache transaction is already managed")
	}
	defer cacheTransactions.Delete(tx)
	defer t.rollback() //nolint:errcheck
	if err := run(ctx); err != nil {
		return false, err
	}
	if !commit {
		return false, t.rollback()
	}
	unconfirmed, err := t.commit(ctx)
	pending.mu.Lock()
	writes, onCommit := pending.writes, pending.onCommit
	pending.mu.Unlock()
	for _, invalidate := range writes {
		invalidate(context.WithoutCancel(ctx))
	}
	if err == nil && !unconfirmed {
		for _, publish := range onCommit {
			publish()
		}
	}
	return unconfirmed, err
}

// CacheFillStarter lets a shared cache observe the start of a source read.
// Pass the returned context to Set so it can detect intervening writes.
type CacheFillStarter interface {
	BeginCacheFill(context.Context) context.Context
}

// ResponseCacheFencer suspends dependencies written by a caller-managed SQL
// transaction whose completion GraphJin cannot observe.
type ResponseCacheFencer interface {
	FenceCacheRefs(context.Context, []RowRef) error
}

// ResponseCacheProvider defines the interface for response caching.
// This is implemented by the service layer (serv package) to provide
// Redis-based caching with row-level invalidation.
type ResponseCacheProvider interface {
	// Get retrieves a cached response by key.
	// Returns (data, isStale, found). isStale is true if the entry is past soft TTL (SWR).
	Get(ctx context.Context, key string) (data []byte, isStale bool, found bool)

	// Set stores a response with dependency refs for invalidation.
	// refs may represent DB rows/tables, filesystem keys/prefixes, or resolver outputs.
	// queryStartTime is used for race condition detection.
	Set(ctx context.Context, key string, data []byte, refs []RowRef, queryStartTime time.Time) error

	// InvalidateRows invalidates cache entries for dependency refs.
	InvalidateRows(ctx context.Context, refs []RowRef) error
}

// CacheEntryOptions lets callers narrow cache lifetime for one entry without
// changing provider-wide defaults.
type CacheEntryOptions struct {
	// HardTTL caps the provider hard TTL. Providers must not extend their
	// configured TTL to satisfy this value.
	HardTTL time.Duration
	// FreshTTL caps the provider fresh TTL used for SWR. Providers must not
	// extend their configured fresh TTL to satisfy this value.
	FreshTTL time.Duration
	// NoStore tells providers to skip storing this entry.
	NoStore bool
}

// ResponseCacheProviderWithOptions is an optional extension implemented by
// providers that can honor per-entry cache lifetime options.
type ResponseCacheProviderWithOptions interface {
	SetWithOptions(
		ctx context.Context,
		key string,
		data []byte,
		refs []RowRef,
		queryStartTime time.Time,
		opts CacheEntryOptions,
	) error
}

// RefreshFn produces a fresh response for stale-while-revalidate.
// Implementations should run the original query and return cleaned response
// bytes plus row references suitable for cache indexing.
type RefreshFn func() (data []byte, refs []RowRef, err error)

// RefreshFnWithOptions is the option-aware equivalent of RefreshFn.
type RefreshFnWithOptions func() (data []byte, refs []RowRef, opts CacheEntryOptions, err error)

// SWRRefresher is an optional interface a ResponseCacheProvider can implement
// to support stale-while-revalidate background refreshes. When the cache
// returns isStale=true on Get, callers may submit a refresh job; the provider
// is responsible for de-duplicating concurrent submissions for the same key
// and bounding the worker pool to avoid runaway goroutines.
//
// SubmitRefresh returns true if the job was accepted, false if the worker
// pool is full or shutting down. The cache provider runs the RefreshFn,
// stores the resulting data on success, and records the refresh in metrics.
type SWRRefresher interface {
	SubmitRefresh(key string, fn RefreshFn) bool
}

// SWRRefresherWithOptions is an optional extension for providers that can
// store SWR refresh results with per-entry cache lifetime options.
type SWRRefresherWithOptions interface {
	SubmitRefreshWithOptions(key string, fn RefreshFnWithOptions) bool
}

// Cache provides local in-memory caching for APQ and introspection
type Cache struct {
	cache *lru.TwoQueueCache[string, []byte]
}

// initCache initializes the cache
func (gj *graphjinEngine) initCache() (err error) {
	gj.cache.cache, err = lru.New2Q[string, []byte](5000)
	return
}

// Get returns the value from the cache
func (c Cache) Get(key string) (val []byte, fromCache bool) {
	val, fromCache = c.cache.Get(key)
	return
}

// Set sets the value in the cache
func (c Cache) Set(key string, val []byte) {
	c.cache.Add(key, val)
}
