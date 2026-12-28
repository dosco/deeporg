package taskqueue

import (
	"testing"
	"time"

	"github.com/dosco/graphjin/serv/v4/internal/testredis"
)

func TestSameOwnerAfterColdRestart(t *testing.T) {
	rc := testredis.StartRestartableTCP(t, false)
	ctx := t.Context()
	const key = "lease:{cold}"
	acquire := func() string {
		t.Helper()
		token, fence, err := Acquire(ctx, rc.Client, key, "counter:{cold}", "node", time.Minute)
		if err != nil || fence != 1 || token == "" {
			t.Fatalf("acquire: fence=%d err=%v", fence, err)
		}
		return token
	}
	old := acquire()
	rc.Kill(t)
	rc.Start(t)
	fresh := acquire()
	if ok, err := Renew(ctx, rc.Client, key, old, time.Minute); ok || err != nil {
		t.Fatalf("stale renew = %v, %v", ok, err)
	}
	if err := Release(ctx, rc.Client, key, old); err != nil {
		t.Fatal(err)
	}
	if ok, err := Renew(ctx, rc.Client, key, fresh, time.Minute); !ok || err != nil {
		t.Fatalf("replacement lost = %v, %v", ok, err)
	}
}
