package coordinator

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/tasks"
	"github.com/swarm-project/swarm/internal/verification"
	"github.com/swarm-project/swarm/internal/workloads"
)

type monteCarloTestParams struct {
	Count int64  `json:"count"`
	Seed  uint32 `json:"seed"`
}

func TestStateSnapshotRestoresTerminalResultsAndFailsInterruptedJobs(t *testing.T) {
	stateDir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	cfg := DefaultConfig()
	cfg.StateDir = stateDir
	cfg.Verification = verification.Sampled
	first := New(cfg, log)
	sess := first.CreateSession("persistence")
	ctx, cancel := context.WithCancel(context.Background())
	first.Start(ctx)
	defer func() {
		cancel()
		first.Stop()
	}()

	payload := protocol.JobSubmitPayload{
		WorkloadID:   "montecarlo",
		Config:       json.RawMessage(`{"samples":2000,"samplesPerTask":1000,"seed":7,"quantity":"pi"}`),
		Scheduler:    "roundrobin",
		Verification: "sampled",
	}
	completedJob, err := first.SubmitJob(sess.ID, payload)
	if err != nil {
		t.Fatal(err)
	}

	first.mu.Lock()
	for _, task := range first.tasks.ByJob(completedJob.ID) {
		var p monteCarloTestParams
		if err := json.Unmarshal(task.Params, &p); err != nil {
			first.mu.Unlock()
			t.Fatal(err)
		}
		data := make([]byte, 4)
		binary.LittleEndian.PutUint32(data, workloads.CountInside(p.Seed, p.Count))
		if err := first.tasks.Force(task.ID, tasks.Completed, func(updated *tasks.Task) {
			updated.Result = &tasks.Result{
				Data: data, Bytes: len(data), WorkerID: "test-worker", Verified: true,
			}
			updated.CompletedAt = time.Now().UTC()
		}); err != nil {
			first.mu.Unlock()
			t.Fatal(err)
		}
		if err := first.jobs.PutResult(completedJob.ID, task.ID, data); err != nil {
			first.mu.Unlock()
			t.Fatal(err)
		}
	}
	first.jobs.SetOutput(completedJob.ID, json.RawMessage(`{"estimate":3.14}`), json.RawMessage(`{"tasks":2}`))
	first.jobs.SetState(completedJob.ID, jobs.Completed, "")
	first.metrics.Finish(completedJob.ID)
	first.mu.Unlock()

	interruptedJob, err := first.SubmitJob(sess.ID, payload)
	if err != nil {
		t.Fatal(err)
	}
	first.mu.Lock()
	lastSeq := first.events.NextSeq() - 1
	first.mu.Unlock()
	if err := first.SaveState(); err != nil {
		t.Fatal(err)
	}

	second := New(cfg, log)
	if err := second.LoadState(); err != nil {
		t.Fatal(err)
	}
	restoredSession, err := second.AuthorizeHostByCode(sess.Code, sess.HostToken)
	if err != nil {
		t.Fatalf("host token did not survive restore: %v", err)
	}
	if restoredSession.ID != sess.ID {
		t.Fatalf("restored session id = %s, want %s", restoredSession.ID, sess.ID)
	}
	if _, err := second.AuthorizeHostByCode(sess.Code, sess.ParticipantToken); err == nil {
		t.Fatal("participant token was accepted as a host token after restore")
	}

	restored, ok := second.JobByID(completedJob.ID)
	if !ok || restored.State != jobs.Completed {
		t.Fatalf("completed job state = %v, present = %v", restored, ok)
	}
	results := second.JobResults(completedJob.ID)
	if len(results) != 2 {
		t.Fatalf("restored results = %d, want 2", len(results))
	}
	for _, record := range results {
		var body struct {
			Data string `json:"data"`
		}
		if err := json.Unmarshal(record, &body); err != nil {
			t.Fatal(err)
		}
		data, err := base64.StdEncoding.DecodeString(body.Data)
		if err != nil || len(data) != 4 {
			t.Fatalf("restored result data = %x, error = %v", data, err)
		}
	}
	if _, ok := second.JobReport(completedJob.ID); !ok {
		t.Fatal("completed job metrics were not restored")
	}
	var output map[string]any
	if err := json.Unmarshal(restored.Output, &output); err != nil {
		t.Fatal(err)
	}
	if output["estimate"] != 3.14 {
		t.Fatalf("restored output = %s", restored.Output)
	}

	interrupted, ok := second.JobByID(interruptedJob.ID)
	if !ok || interrupted.State != jobs.Failed {
		t.Fatalf("interrupted job state = %v, present = %v", interrupted, ok)
	}
	if interrupted.FailureReason != "interrupted by coordinator restart" {
		t.Fatalf("interrupted job reason = %q", interrupted.FailureReason)
	}
	for _, task := range second.tasks.ByJob(interrupted.ID) {
		if task.State != tasks.Failed {
			t.Fatalf("interrupted task %s state = %s, want FAILED", task.ID, task.State)
		}
		if task.LeaseID != "" || !task.LeaseExpiry.IsZero() {
			t.Fatalf("interrupted task %s retained lease data", task.ID)
		}
	}

	restoredEvents := second.RecentEvents(lastSeq, 10)
	if len(restoredEvents) != 1 || restoredEvents[0].Type != events.CoordinatorRestored {
		t.Fatalf("restore events = %+v", restoredEvents)
	}
	if restoredEvents[0].Seq != lastSeq+1 {
		t.Fatalf("restore event seq = %d, want %d", restoredEvents[0].Seq, lastSeq+1)
	}
}
