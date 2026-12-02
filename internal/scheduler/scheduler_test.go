package scheduler

import "testing"

func sample() Snapshot {
	return Snapshot{
		JobID: "j",
		Tasks: []TaskView{
			{ID: "t1", Kernel: "mandelbrot.v1", Size: 100, Seq: 0},
			{ID: "t2", Kernel: "mandelbrot.v1", Size: 400, Seq: 1},
			{ID: "t3", Kernel: "wasm.v1", Size: 200, Seq: 2},
		},
		Workers: []WorkerView{
			{ID: "fast", SlotsFree: 2, Throughput: 1000, Kernels: []string{"mandelbrot.v1"}},
			{ID: "slow", SlotsFree: 1, Throughput: 100, Kernels: []string{"mandelbrot.v1"}},
		},
	}
}

func TestPullRespectsKernelCompatibilityAndOrder(t *testing.T) {
	id, ok := NewPull().Pick(sample(), "fast")
	if !ok || id != "t1" {
		t.Fatalf("pull picked %q (ok=%v), want t1", id, ok)
	}
}

func TestStaticPartitionsEqually(t *testing.T) {
	s := NewStatic()
	s.OnJobStart("j",
		[]TaskView{{ID: "t1"}, {ID: "t2"}, {ID: "t3"}, {ID: "t4"}},
		[]WorkerView{{ID: "a"}, {ID: "b"}},
	)
	a, ok := s.Pick(Snapshot{JobID: "j", Tasks: []TaskView{
		{ID: "t1"}, {ID: "t2"}, {ID: "t3"}, {ID: "t4"},
	}, Workers: []WorkerView{{ID: "a", SlotsFree: 2}, {ID: "b", SlotsFree: 2}}}, "a")
	if !ok || a != "t1" {
		t.Fatalf("static picked %q for a", a)
	}
}

func TestAdaptivePrefersLargeTasksForFastWorkers(t *testing.T) {
	snap := sample()
	fast, ok := NewAdaptive().Pick(snap, "fast")
	if !ok || fast != "t2" {
		t.Fatalf("fast worker got %q, want largest compatible t2", fast)
	}
	slow, ok := NewAdaptive().Pick(snap, "slow")
	if !ok || slow != "t1" {
		t.Fatalf("slow worker got %q, want smallest compatible t1", slow)
	}
}

func TestNoCapacityMeansNoAssignment(t *testing.T) {
	snap := sample()
	snap.Workers[0].SlotsFree = 0
	if _, ok := NewPull().Pick(snap, "fast"); ok {
		t.Fatal("worker with no free slots must not receive a task")
	}
}

func TestRegistryNames(t *testing.T) {
	names := NewRegistry().Names()
	if len(names) != 4 {
		t.Fatalf("expected 4 policies, got %v", names)
	}
}

func TestStaticRecoversReservedTasksOnWorkerLoss(t *testing.T) {
	s := NewStatic()
	tasks := []TaskView{
		{ID: "t1", Seq: 0}, {ID: "t2", Seq: 1},
		{ID: "t3", Seq: 2}, {ID: "t4", Seq: 3},
	}
	workers := []WorkerView{{ID: "a", SlotsFree: 4}, {ID: "b", SlotsFree: 4}}
	s.OnJobStart("j", tasks, workers)

	released := s.OnWorkerReleased("j", "a")
	if len(released) != 2 {
		t.Fatalf("released %v, want two reserved tasks", released)
	}
	seen := map[string]bool{}
	for _, id := range released {
		if id != "t1" && id != "t3" {
			t.Fatalf("released unexpected task %q", id)
		}
		seen[id] = true
	}
	if len(seen) != 2 {
		t.Fatalf("duplicate released tasks: %v", released)
	}

	snap := Snapshot{JobID: "j", Tasks: tasks, Workers: workers}
	got := make(map[string]bool)
	for i := 0; i < 4; i++ {
		id, ok := s.Pick(snap, "b")
		if !ok {
			t.Fatalf("pick %d failed; worker b cannot recover all tasks", i)
		}
		if got[id] {
			t.Fatalf("task %q assigned twice", id)
		}
		got[id] = true
	}
	if len(got) != 4 {
		t.Fatalf("recovered tasks = %v, want all four", got)
	}
}

func TestStaticJobStartedBeforeWorkersJoins(t *testing.T) {
	s := NewStatic()
	tasks := []TaskView{{ID: "t1", Seq: 0}, {ID: "t2", Seq: 1}, {ID: "t3", Seq: 2}}
	s.OnJobStart("j", tasks, nil)

	snap := Snapshot{
		JobID:   "j",
		Tasks:   tasks,
		Workers: []WorkerView{{ID: "late", SlotsFree: 3}},
	}
	got := make(map[string]bool)
	for i := 0; i < 3; i++ {
		id, ok := s.Pick(snap, "late")
		if !ok {
			t.Fatalf("late worker pick %d failed", i)
		}
		got[id] = true
	}
	if len(got) != 3 {
		t.Fatalf("late worker received %v, want all three tasks", got)
	}
}

func TestStaticMovesReservationToSpillWhenWorkerBecomesIncompatible(t *testing.T) {
	s := NewStatic()
	tasks := []TaskView{
		{ID: "fractal", Kernel: "mandelbrot.v1", Seq: 0},
		{ID: "image", Kernel: "image.filter.v1", Seq: 1},
	}
	startWorkers := []WorkerView{
		{ID: "a", SlotsFree: 4, Kernels: []string{"mandelbrot.v1", "image.filter.v1"}},
	}
	s.OnJobStart("j", tasks, startWorkers)

	// Worker a loses the fractal kernel before picking. The reserved fractal
	// task must become recoverable by a compatible worker instead of remaining
	// in a now-incompatible reservation bucket.
	changedWorkers := []WorkerView{
		{ID: "a", SlotsFree: 4, Kernels: []string{"image.filter.v1"}},
		{ID: "b", SlotsFree: 4, Kernels: []string{"mandelbrot.v1"}},
	}
	snap := Snapshot{JobID: "j", Tasks: tasks, Workers: changedWorkers}
	if id, ok := s.Pick(snap, "a"); !ok || id != "image" {
		t.Fatalf("worker a got %q, want image after capability change", id)
	}
	if id, ok := s.Pick(snap, "b"); !ok || id != "fractal" {
		t.Fatalf("worker b got %q, want spilled fractal task", id)
	}
}

func TestStaticRespectsKernelCompatibility(t *testing.T) {
	s := NewStatic()
	tasks := []TaskView{
		{ID: "fractal", Kernel: "mandelbrot.v1", Seq: 0},
		{ID: "image", Kernel: "image.filter.v1", Seq: 1},
		{ID: "generic", Seq: 2},
	}
	workers := []WorkerView{
		{ID: "a", SlotsFree: 4, Kernels: []string{"mandelbrot.v1"}},
		{ID: "b", SlotsFree: 4, Kernels: []string{"image.filter.v1"}},
	}
	s.OnJobStart("j", tasks, workers)
	snap := Snapshot{JobID: "j", Tasks: tasks, Workers: workers}

	if id, ok := s.Pick(snap, "a"); !ok || id != "fractal" {
		t.Fatalf("worker a got %q, want fractal", id)
	}
	if id, ok := s.Pick(snap, "b"); !ok || id != "image" {
		t.Fatalf("worker b got %q, want image", id)
	}
	if id, ok := s.Pick(snap, "a"); !ok || id != "generic" {
		t.Fatalf("worker a got %q, want kernel-agnostic generic task", id)
	}
}
