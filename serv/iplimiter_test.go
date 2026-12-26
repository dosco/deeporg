package serv

import (
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

func TestIPLimitersShareBurstOnlyWithinServer(t *testing.T) {
	buckets := newIPLimiters()
	var wins atomic.Int32
	var group sync.WaitGroup
	for range 64 {
		group.Add(1)
		go func() {
			defer group.Done()
			if buckets.get("addr:192.0.2.3", 0.01, 1).Allow() {
				wins.Add(1)
			}
		}()
	}
	group.Wait()
	if wins.Load() != 1 {
		t.Fatalf("allowed %d out of a burst of one", wins.Load())
	}
	if !newIPLimiters().get("addr:192.0.2.3", 0.01, 1).Allow() {
		t.Fatal("shared quota with another server")
	}
}

func TestIPLimitersForwardedAddress(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-For", "192.0.2.8, 192.0.2.9")
	r.RemoteAddr = "203.0.113.2:8000"
	if addr := clientAddressWithHeader(r, "X-Forwarded-For"); addr != "addr:203.0.113.2" {
		t.Fatal(addr)
	}
	r.RemoteAddr = "127.0.0.1:8000"
	if addr := clientAddressWithHeader(r, ""); addr != "addr:127.0.0.1" {
		t.Fatal(addr)
	}
	if addr := clientAddressWithHeader(r, "X-Forwarded-For"); addr != "addr:192.0.2.9" {
		t.Fatal(addr)
	}
}
