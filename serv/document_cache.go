package serv

import (
	"encoding/json"
	"sync"
	"time"
	"weak"

	"github.com/dosco/graphjin/core/v4"
)

// This cache belongs to one service. Only a control change can reuse a
// result. The stored evidence goes through the same check as a fresh read.
const (
	documentCacheTTL     = 30 * time.Second
	documentCacheBytes   = 8 << 20
	documentCacheEntries = 64
)

type documentCachedRead struct {
	Result   documentResult
	Evidence []core.AuditFragment
	RawBytes int
}

type documentCacheEntry struct {
	scope, key string
	at         time.Time
	body       []byte
}

type documentCache struct {
	mu      sync.Mutex
	runtime weak.Pointer[runtimeSnapshot]
	entries []documentCacheEntry
}

func (c *documentCache) get(rt *runtimeSnapshot, scope, key string, now time.Time) (documentCachedRead, time.Time, bool) {
	c.mu.Lock()
	var hit documentCacheEntry
	if rt == c.runtime.Value() {
		for _, e := range c.entries {
			if e.scope == scope && e.key == key && !now.Before(e.at) && now.Sub(e.at) < documentCacheTTL {
				hit = e
				break
			}
		}
	}
	c.mu.Unlock()
	// Decode into request-local maps. A caller can never modify cached rows.
	var read documentCachedRead
	if hit.body != nil && json.Unmarshal(hit.body, &read) == nil {
		return read, hit.at, true
	}
	return documentCachedRead{}, time.Time{}, false
}

// Publish all successful reads together. A refresh evicts the document's
// other parameter combinations. Hits never extend a result's lifetime.
func (c *documentCache) put(rt *runtimeSnapshot, scope string, started time.Time, refresh bool, pending map[string]documentCachedRead) {
	if len(pending) == 0 {
		return
	}
	next := make([]documentCacheEntry, 0, documentCacheEntries)
	size := 0
	for k, read := range pending {
		body, err := json.Marshal(read)
		if err != nil || size+len(body) > documentCacheBytes {
			return
		}
		next = append(next, documentCacheEntry{scope, k, started, body})
		size += len(body)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runtime.Value() == rt {
		for _, e := range c.entries {
			if e.scope == scope {
				if e.at.After(started) {
					return
				} // superseded request
				if _, replaced := pending[e.key]; refresh || replaced {
					continue
				}
			}
			if started.Sub(e.at) >= documentCacheTTL || size+len(e.body) > documentCacheBytes {
				continue
			}
			if len(next) >= documentCacheEntries {
				break
			}
			next = append(next, e)
			size += len(e.body)
		}
	}
	c.runtime, c.entries = weak.Make(rt), next
}
