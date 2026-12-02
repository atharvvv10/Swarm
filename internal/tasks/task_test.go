package tasks

import (
	"encoding/json"
	"testing"
	"time"
)

func TestStateMachineRejectsInvalidTransitions(t *testing.T) {
	if !CanTransition(Queued, Leased) {
		t.Fatal("QUEUED -> LEASED must be legal")
	}
	if CanTransition(Completed, Queued) {
		t.Fatal("COMPLETED -> QUEUED must be rejected")
	}
	if CanTransition(Queued, Completed) {
		t.Fatal("QUEUED -> COMPLETED must be rejected")
	}
}

func TestStoreTransitionAndDuplicateResultShape(t *testing.T) {
	s := NewStore()
	task := &Task{
		ID: "j-1", JobID: "j", SpecID: "m-0000", State: Queued,
		Params: json.RawMessage(`{"tileX":0}`), MaxAttempts: 2,
		CreatedAt: time.Now(), Size: 100,
	}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(task); err == nil {
		t.Fatal("duplicate task id must be rejected")
	}
	if err := s.Transition("j-1", Leased, func(x *Task) {
		x.LeaseID = "lease-1"
		x.WorkerID = "w1"
		x.AssignedAt = time.Now()
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition("j-1", Running, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition("j-1", Completed, func(x *Task) {
		x.Result = &Result{Checksum: 42, Bytes: 16}
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition("j-1", Queued, nil); err == nil {
		t.Fatal("transition out of COMPLETED must fail")
	}
	counts := s.Counts("j")
	if counts[Completed] != 1 {
		t.Fatalf("expected 1 completed, got %v", counts)
	}
}

func TestExpiredLeases(t *testing.T) {
	s := NewStore()
	now := time.Now()
	for _, tc := range []struct {
		id     string
		state  State
		expiry time.Time
	}{
		{"a", Leased, now.Add(-time.Second)},
		{"b", Running, now.Add(time.Hour)},
		{"c", Queued, now.Add(-time.Hour)},
	} {
		if err := s.Add(&Task{ID: tc.id, JobID: "j", State: tc.state, LeaseExpiry: tc.expiry}); err != nil {
			t.Fatal(err)
		}
	}
	got := s.ExpiredLeases(now)
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("unexpected expired leases: %v", got)
	}
}
