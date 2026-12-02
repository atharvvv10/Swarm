package coordinator

import (
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/scheduler"
	"github.com/swarm-project/swarm/internal/tasks"
)

type cleanupRecorder struct {
	ends int
}

func (r *cleanupRecorder) Name() string { return "recording" }
func (r *cleanupRecorder) Pick(scheduler.Snapshot, string) (string, bool) {
	return "", false
}
func (r *cleanupRecorder) OnJobStart(string, []scheduler.TaskView, []scheduler.WorkerView) {}
func (r *cleanupRecorder) OnJobEnd(string)                                                 { r.ends++ }
func (r *cleanupRecorder) OnTaskReleased(string, string, string)                           {}
func (r *cleanupRecorder) OnWorkerReleased(string, string) []string                        { return nil }

func TestConfigValidateRejectsImpossibleValues(t *testing.T) {
	valid := DefaultConfig()
	if err := valid.Validate(); err != nil {
		t.Fatalf("default config rejected: %v", err)
	}

	cases := map[string]func(*Config){
		"session ttl":       func(c *Config) { c.SessionTTL = 0 },
		"heartbeat timeout": func(c *Config) { c.HeartbeatTimeout = -time.Second },
		"lease below hb":    func(c *Config) { c.LeaseTimeout = c.HeartbeatTimeout - time.Second },
		"max attempts":      func(c *Config) { c.MaxAttempts = 0 },
		"verification":      func(c *Config) { c.Verification = "bogus" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := DefaultConfig()
			mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("invalid %s config accepted", name)
			}
		})
	}
}

func TestUnknownSchedulerDoesNotMutateStores(t *testing.T) {
	cfg := DefaultConfig()
	cfg.StateDir = ""
	c := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s := c.sessions.Create("validation")

	_, err := c.SubmitJob(s.ID, protocol.JobSubmitPayload{
		WorkloadID: "mandelbrot", Scheduler: "does-not-exist",
		Config: json.RawMessage(`{"width":64,"height":64,"maxIter":32,"zoom":1,"centerX":-0.5,"centerY":0,"tileSize":64,"palette":"viridis"}`),
	})
	if err == nil {
		t.Fatal("unknown scheduler was accepted")
	}
	if got := len(c.jobs.List(s.ID)); got != 0 {
		t.Fatalf("ghost jobs after rejected submit: %d", got)
	}
	if got := len(c.tasks.Snapshot("")); got != 0 {
		t.Fatalf("ghost tasks after rejected submit: %d", got)
	}
}

func TestSchedulerCleanupRunsForEveryTerminalState(t *testing.T) {
	states := []struct {
		name  string
		state jobs.State
	}{
		{name: "completed", state: jobs.Completed},
		{name: "failed", state: jobs.Failed},
		{name: "cancelled", state: jobs.Cancelled},
	}
	for _, tc := range states {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.StateDir = ""
			c := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
			recorder := &cleanupRecorder{}
			c.schedulers.Add(recorder)
			s := c.sessions.Create("cleanup")

			jobID := "job-" + tc.name
			if err := c.jobs.Add(&jobs.Job{
				ID: jobID, SessionID: s.ID, WorkloadID: "mandelbrot",
				Scheduler: recorder.Name(), State: jobs.Running,
				Results: map[string][]byte{}, ResultMetadata: map[string]json.RawMessage{},
			}); err != nil {
				t.Fatal(err)
			}
			c.metrics.Start(jobID, s.ID, "mandelbrot", recorder.Name(), "distributed", "sampled")

			c.mu.Lock()
			c.endJobLocked(jobID, tc.state, "test", "test.event", "test", nil)
			c.mu.Unlock()

			if recorder.ends != 1 {
				t.Fatalf("OnJobEnd called %d times, want 1", recorder.ends)
			}
			j, _ := c.jobs.Get(jobID)
			if j.State != tc.state || j.CompletedAt.IsZero() {
				t.Fatalf("terminal job = %+v, want state %s with timestamp", *j, tc.state)
			}
		})
	}
}

func TestFailedTaskInFinalJobReleasesLeaseFields(t *testing.T) {
	c, s := recoveryTestCoordinator(1)
	w := registerRecoveryWorker(t, c, s, "final-fail")
	taskID := addRecoveryJob(t, c, s, "job-final-fail", 1, "distributed")
	leaseRecoveryTask(t, c, taskID, w.ID, "lease-final-fail")

	c.mu.Lock()
	c.requeueLocked(taskID, "terminal failure", false, taskFailure)
	c.mu.Unlock()

	tk, _ := c.tasks.Get(taskID)
	if tk.State != tasks.Failed || tk.WorkerID != "" || tk.LeaseID != "" || !tk.LeaseExpiry.IsZero() {
		t.Fatalf("failed task retained lease state: %+v", *tk)
	}
}
