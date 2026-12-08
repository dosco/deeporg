package serv

import (
	"testing"
	"time"
)

// A reader may take the lock again while a commit waits for it: a projection
// refresh reaches a system root's read handler. With sync.RWMutex the second
// read waits for the commit, which waits for the first read.
func TestRuntimeSwapLockNestedReadWhileCommitWaits(t *testing.T) {
	var l runtimeSwapLock
	l.RLock()

	committed := make(chan struct{})
	go func() {
		l.Lock()
		close(committed)
		l.Unlock()
	}()
	// Let the commit start waiting.
	time.Sleep(20 * time.Millisecond)

	nested := make(chan struct{})
	go func() {
		l.RLock()
		l.RUnlock()
		close(nested)
	}()
	select {
	case <-nested:
	case <-time.After(2 * time.Second):
		t.Fatal("a nested read waited for a commit that waits for the outer read")
	}
	select {
	case <-committed:
		t.Fatal("the commit ran while a read held the lock")
	default:
	}
	l.RUnlock()
	select {
	case <-committed:
	case <-time.After(2 * time.Second):
		t.Fatal("the commit did not run once the reads ended")
	}
}

// A read waits while a commit writes.
func TestRuntimeSwapLockReadWaitsForCommit(t *testing.T) {
	var l runtimeSwapLock
	l.Lock()
	read := make(chan struct{})
	go func() {
		l.RLock()
		close(read)
		l.RUnlock()
	}()
	select {
	case <-read:
		t.Fatal("a read ran while a commit was writing")
	case <-time.After(50 * time.Millisecond):
	}
	l.Unlock()
	select {
	case <-read:
	case <-time.After(2 * time.Second):
		t.Fatal("the read did not run after the commit")
	}
}
