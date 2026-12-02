package transport

import (
	"testing"
	"time"
)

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
