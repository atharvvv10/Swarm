package transport

import (
	"testing"
	"time"

	"github.com/swarm-project/swarm/internal/protocol"
)

func TestBroadcastHostsSkipsWorkersAndOtherSessions(t *testing.T) {
	host := NewClient("host", 4)
	host.SetIdentity("host", "session")
	worker := NewClient("worker", 4)
	worker.SetIdentity("participant", "session")
	other := NewClient("other", 4)
	other.SetIdentity("host", "other session")
	hub := &Hub{clients: map[string]*Client{"host": host, "worker": worker, "other": other}}

	hub.BroadcastHosts("session", func() protocol.Message {
		return protocol.New(protocol.SessionState, "snapshot", "session", nil)
	})
	hub.BroadcastEvent("session", "event")
	if len(host.out) != 2 || len(worker.out) != 0 || len(other.out) != 0 {
		t.Fatalf("dashboard frames queued for host=%d, worker=%d, other session=%d",
			len(host.out), len(worker.out), len(other.out))
	}

	delete(hub.clients, "host")
	hub.BroadcastHosts("session", func() protocol.Message {
		t.Fatal("built a dashboard frame with no host present")
		return protocol.Message{}
	})
}

func TestAcquireBackpressuresWithoutDropping(t *testing.T) {
	cfg := Config{RatePerSec: 4}
	c := &Client{tokens: 4, lastRefill: time.Now()}

	start := time.Now()
	for i := 0; i < 8; i++ {
		c.acquire(cfg)
	}
	elapsed := time.Since(start)

	c.mu.Lock()
	received := c.received
	c.mu.Unlock()

	if received != 8 {
		t.Fatalf("received = %d, want 8 (rate limiting must backpressure, not drop)", received)
	}
	// Four tokens are available immediately; the next four refill at 4/s.
	if elapsed < 900*time.Millisecond {
		t.Fatalf("elapsed = %s, want at least 900ms of backpressure", elapsed)
	}
}
