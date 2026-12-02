package cluster

import (
	"strings"
	"testing"

	"github.com/swarm-project/swarm/internal/protocol"
)

func testCapabilities() protocol.CapabilitiesPayload {
	return protocol.CapabilitiesPayload{
		LogicalConcurrency: 2,
		Kernels:            []string{"mandelbrot.v1"},
		Wasm:               true,
		ResourceProfile:    "balanced",
		MaxWorkers:         2,
	}
}

func TestRegistrationOwnsExclusiveConnection(t *testing.T) {
	r := NewRegistry()
	w, _, err := r.Register("session", "alpha", "credential", "instance-1", "conn-1", testCapabilities())
	if err != nil {
		t.Fatal(err)
	}
	if !r.OwnedBy(w.ID, "conn-1") || r.OwnedBy(w.ID, "conn-2") {
		t.Fatal("registration did not bind the first connection exclusively")
	}
	if _, _, err := r.Register("session", "alpha", "credential", "instance-1", "conn-2", testCapabilities()); err == nil {
		t.Fatal("second live registration replaced the first connection")
	}
	if !r.OwnedBy(w.ID, "conn-1") {
		t.Fatal("failed duplicate registration changed ownership")
	}

	leases, ok := r.MarkDisconnected(w.ID)
	if !ok || len(leases) != 0 {
		t.Fatalf("unexpected disconnect result: leases=%v ok=%v", leases, ok)
	}
	if r.OwnedBy(w.ID, "conn-1") {
		t.Fatal("disconnect left the old connection as owner")
	}
	reconnected, isReconnect, err := r.Register("session", "alpha", "credential", "instance-1", "conn-2", testCapabilities())
	if err != nil || !isReconnect || reconnected.ID != w.ID {
		t.Fatalf("reconnect failed: worker=%+v reconnect=%v err=%v", reconnected, isReconnect, err)
	}
	if !r.OwnedBy(w.ID, "conn-2") || r.OwnedBy(w.ID, "conn-1") {
		t.Fatal("reconnect did not transfer exclusive ownership")
	}
}

func TestRegisterRejectsMissingConnection(t *testing.T) {
	r := NewRegistry()
	_, _, err := r.Register("session", "alpha", "credential", "instance-1", "", testCapabilities())
	if err == nil || !strings.Contains(err.Error(), "connection id") {
		t.Fatalf("expected missing connection id error, got %v", err)
	}
}
