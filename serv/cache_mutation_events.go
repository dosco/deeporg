package serv

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/redis/go-redis/v9"
)

// An in-memory cache needs its own reader. Replicas using the same Redis
// cache may share a position because invalidation updates that shared cache.
func (s *graphjinService) startMutationEventReplay() {
	if s.cache == nil || len(s.conf().Caching.MutationEventSources) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.addCloseFn(cancel)
	for _, source := range s.conf().Caching.MutationEventSources {
		s.revisionConsumerWG.Go(func() {
			var cursor mutationEventCursor
			for ctx.Err() == nil {
				// Limit each lock hold to one page, even after a long outage.
				s.runtimeSwapMu.RLock()
				page, stop := context.WithTimeout(ctx, 5*time.Second)
				n, err := s.replayMutationEvents(page, source, &cursor)
				stop()
				s.runtimeSwapMu.RUnlock()
				if err != nil && ctx.Err() == nil && s.log != nil {
					s.log.Warnf("replay cache invalidations for %s: %v", source, err)
				}
				if err == nil && n == 100 {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
			}
		})
	}
}

type mutationEventCursor struct {
	binding  string
	position int64
}

// Compare the exact decimal strings. Redis Lua numbers lose precision for
// large positions. A concurrent reader may already have advanced the cursor.
const advanceMutationCursor = `
if (redis.call('GET', KEYS[1]) or '0') == ARGV[1] then
  redis.call('SET', KEYS[1], ARGV[2])
  return 1
end
return 0`

func (s *graphjinService) replayMutationEvents(ctx context.Context, source string, cursor *mutationEventCursor) (int, error) {
	rt := s.runtime()
	if rt.gj == nil || rt.conf == nil {
		return 0, core.ErrMutationEventsUnavailable
	}
	db, ok := rt.conf.Core.Resolved.Databases[source]
	if !ok {
		return 0, core.ErrMutationEventsUnavailable
	}
	// A source name can be repointed during setup. Do not reuse a different
	// physical journal's high-water mark or expose its DSN in Redis.
	binding := documentHash(source, db.Type, db.Host, db.Port, db.DBName, db.Path, db.ConnString)
	if cursor.binding != binding {
		*cursor = mutationEventCursor{binding: binding}
	}
	after := cursor.position
	shared, _ := s.cache.(*RedisCache)
	var key string
	if shared != nil {
		key = cachePrefix + ":" + shared.scope + "mutation-events:" + binding
		var err error
		after, err = shared.client.Get(ctx, key).Int64()
		if err != nil && !errors.Is(err, redis.Nil) {
			return 0, err
		}
	}
	events, err := rt.gj.ReadMutationEvents(ctx, source, after)
	if err != nil || len(events) == 0 {
		return 0, err
	}
	var refs []core.RowRef
	last := after
	for _, event := range events {
		if event.Source != source || event.Position <= last || len(event.Targets) == 0 {
			return 0, fmt.Errorf("invalid mutation event after position %d", last)
		}
		refs = append(refs, event.CacheRefs()...)
		last = event.Position
	}
	// Persist only after invalidation succeeds. A crash between the two
	// operations causes harmless repeat invalidation on the next pass.
	if err := rt.gj.InvalidateCacheRefs(ctx, refs); err != nil {
		return 0, err
	}
	if shared != nil {
		if err := shared.client.Eval(ctx, advanceMutationCursor, []string{key}, after, last).Err(); err != nil {
			return 0, err
		}
	} else {
		cursor.position = last
	}
	return len(events), nil
}
