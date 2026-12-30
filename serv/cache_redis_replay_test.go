package serv

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dosco/graphjin/core/v4"
	"github.com/redis/go-redis/v9"
)

// Drop the acknowledgement after Redis applied the first dependency update.
type lostCacheReply struct {
	ctx     context.Context
	dropped atomic.Bool
	applied chan struct{}
	resume  chan struct{}
}

func (h *lostCacheReply) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := next(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &lostCacheReplyConn{Conn: conn, hook: h}, nil
	}
}

func (*lostCacheReply) ProcessHook(next redis.ProcessHook) redis.ProcessHook { return next }
func (*lostCacheReply) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

type lostCacheReplyConn struct {
	net.Conn
	hook     *lostCacheReply
	loseNext atomic.Bool
}

func (c *lostCacheReplyConn) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(redisCacheVersion)) && c.hook.dropped.CompareAndSwap(false, true) {
		c.loseNext.Store(true)
	}
	return c.Conn.Write(p)
}

func (c *lostCacheReplyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && c.loseNext.Swap(false) {
		close(c.hook.applied)
		select {
		case <-c.hook.resume:
		case <-c.hook.ctx.Done():
		}
		return 0, io.EOF
	}
	return n, err
}

func TestLostRedisReplyCannotRevivePreviousVersion(t *testing.T) {
	url := os.Getenv("DEEPORG_TEST_QUEUE_CLUSTER")
	if url == "" {
		url = "unix://" + startRedisUnixForTest(t).Options().Addr
	} else {
		t.Setenv("DEEPORG_REDIS_CLUSTER", "true")
		t.Setenv("DEEPORG_TASK_QUEUE", "reply-test-"+taskRandomHex())
	}
	reader, err := NewRedisCache(url, CachingConfig{TTL: 120})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	writer, err := openRedisClientWithTimeout(url, redisConnectTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	hook := &lostCacheReply{ctx: ctx, applied: make(chan struct{}), resume: make(chan struct{})}
	if cluster, ok := writer.(*redis.ClusterClient); ok {
		cluster.OnNewNode(func(node *redis.Client) { node.AddHook(hook) })
	} else {
		writer.AddHook(hook)
	}
	ref := core.DBTableRef("app", "items")
	done := make(chan error, 1)
	go func() {
		pipe := writer.Pipeline()
		pipe.Eval(ctx, redisCacheVersion, []string{reader.depModKey(ref)}, "first-publication", 120000)
		_, err := pipe.Exec(ctx)
		done <- err
	}()
	select {
	case <-hook.applied:
	case <-ctx.Done():
		t.Fatal("first dependency update was never acknowledged by Redis")
	}
	refs := []core.RowRef{ref}
	if err := reader.Set(reader.BeginCacheFill(ctx), "row", []byte("first"), refs, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, hit := reader.Get(ctx, "row"); !hit {
		t.Fatal("expected a warm entry for the first commit")
	}
	if err := reader.InvalidateRows(ctx, refs); err != nil {
		t.Fatal(err)
	}
	close(hook.resume)
	<-done
	if _, _, hit := reader.Get(ctx, "row"); hit {
		t.Fatal("a retransmitted dependency version revived data from the first commit")
	}
}
