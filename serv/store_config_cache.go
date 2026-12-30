package serv

import (
	"context"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4"
)

type storedConfigCache struct {
	backend core.ResponseCacheProvider
	scope   string
	refs    []core.RowRef
}

func newStoredConfigCache(backend core.ResponseCacheProvider, store, schema string) *storedConfigCache {
	scope := "installation-config:" + hashString(store+"\x00"+schema)
	return &storedConfigCache{
		backend: backend,
		scope:   scope,
		refs: []core.RowRef{
			core.DBTableRef(scope, authCols.TableName()),
			core.DBTableRef(scope, srcCols.TableName()),
			core.DBTableRef(scope, ruleCols.TableName()),
		},
	}
}

func (st *sqlAuthStore) configCacheForRead(ctx context.Context) *storedConfigCache {
	if st.configCache == nil || st.tx != nil || core.DataCacheBypassed(ctx) || accessConnection(ctx, st.db) != st.db {
		return nil
	}
	return st.configCache
}

// The current encrypted record always comes from SQL. Including its digest
// prevents reuse when a restore or install reuses a revision number. A CLI
// write is visible even when it has no connection to the server's cache.
func (c *storedConfigCache) key(row *authStoreRow) string {
	return c.scope + ":snapshot:" + strconv.FormatInt(row.version, 10) + ":" + hashString(string(row.data))
}

func (c *storedConfigCache) get(ctx context.Context, key, sealKey string) (string, bool) {
	data, _, found := c.backend.Get(ctx, key)
	if !found {
		return "", false
	}
	doc, err := openStoredConfig(DeriveStoreSecret(sealKey, key), string(data))
	return doc, err == nil
}

func (c *storedConfigCache) put(ctx context.Context, key, sealKey, doc string, start time.Time) {
	if len(doc) > maxResponseSize*3/4 {
		return
	}
	sealed, err := sealStoredConfig(DeriveStoreSecret(sealKey, key), doc)
	if err == nil && len(sealed) <= maxResponseSize {
		_ = c.backend.Set(ctx, key, []byte(sealed), c.refs, start)
	}
}
