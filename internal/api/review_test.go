package api_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/util"
	"github.com/swarm-project/swarm/internal/workloads"
)

func waitInbox(t *testing.T, w *testWorker, messageType string, accept func(*protocol.Message) bool) *protocol.Message {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case msg := <-w.inbox:
			if msg.Type == messageType && (accept == nil || accept(msg)) {
				return msg
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", messageType)
			return nil
		}
	}
}

func TestTaskFailedRejectsSpoofedSession(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess := createSession(t, client, srv.URL)
	w := startWorker(t, ctx, srv.URL, sess, "SpoofCheck", "review-spoof", false)
	waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		for _, worker := range s.Workers {
			if worker.Status == "READY" {
				return true
			}
		}
		return false
	})

	res := request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "mandelbrot", "scheduler": "pull", "mode": "distributed",
		"verification": "sampled",
		"config": map[string]any{
			"width": 64, "height": 64, "maxIter": 32, "zoom": 1,
			"centerX": -0.5, "centerY": 0, "tileSize": 64, "palette": "viridis",
		},
	}, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("submit status %d", res.StatusCode)
	}
	job := decodeResponse[jobInfo](t, res)
	if job.TotalTasks != 1 {
		t.Fatalf("expected one task, got %d", job.TotalTasks)
	}

	var assign protocol.TaskAssignPayload
	select {
	case assign = <-w.assignedCh:
	case <-ctx.Done():
		t.Fatal("timed out waiting for task assignment")
	}

	if err := w.send(protocol.New(protocol.TaskFailed, util.RandomHex(8), "not-the-session", protocol.TaskFailedPayload{
		TaskID: assign.TaskID, LeaseID: assign.LeaseID, Reason: "spoofed failure",
	})); err != nil {
		t.Fatal(err)
	}
	waitInbox(t, w, protocol.Error, func(m *protocol.Message) bool {
		var p protocol.ErrorPayload
		if m.PayloadInto(&p) != nil {
			return false
		}
		return p.Code == "UNAUTHORIZED"
	})

	snap := getSnapshot(t, client, srv.URL, sess)
	if len(snap.Tasks) != 1 || snap.Tasks[0].State != "LEASED" {
		t.Fatalf("spoofed failure changed task state: %+v", snap.Tasks)
	}
	for _, e := range snap.Events {
		if e.Type == "task.failed" && e.JobID == job.ID {
			t.Fatal("spoofed failure produced a task.failed event")
		}
	}

	data, err := workloads.NewMandelbrot().RenderTile(workloads.TaskSpec{
		ID: assign.TaskID, Params: assign.Params, Kind: assign.Kind,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range []protocol.Message{
		protocol.New(protocol.TaskStarted, util.RandomHex(8), assign.JobID, protocol.TaskStartedPayload{
			TaskID: assign.TaskID, JobID: assign.JobID, LeaseID: assign.LeaseID,
		}),
		protocol.New(protocol.TaskResult, util.RandomHex(8), assign.JobID, protocol.TaskResultPayload{
			TaskID: assign.TaskID, JobID: assign.JobID, LeaseID: assign.LeaseID,
			Data:      base64.StdEncoding.EncodeToString(data),
			Checksum:  strconv.FormatUint(util.Checksum64(data), 10),
			ComputeMs: 4, Bytes: len(data),
		}),
	} {
		if err := w.send(msg); err != nil {
			t.Fatal(err)
		}
	}
	waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].ID == job.ID && s.Jobs[0].State == "COMPLETED"
	})
}

func TestInvalidSchedulerRejectedWithoutGhostState(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	sess := createSession(t, client, srv.URL)

	res := request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "mandelbrot", "scheduler": "not-a-policy", "mode": "distributed",
		"config": map[string]any{
			"width": 64, "height": 64, "maxIter": 32, "zoom": 1,
			"centerX": -0.5, "centerY": 0, "tileSize": 64, "palette": "viridis",
		},
	}, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode < http.StatusBadRequest {
		t.Fatalf("invalid scheduler accepted with status %d", res.StatusCode)
	}
	snap := getSnapshot(t, client, srv.URL, sess)
	if len(snap.Jobs) != 0 || len(snap.Tasks) != 0 {
		t.Fatalf("rejected submit left ghost state: jobs=%d tasks=%d", len(snap.Jobs), len(snap.Tasks))
	}

	unauth := request(t, client, http.MethodGet, srv.URL+"/api/sessions/"+sess.Code+"/state", nil, nil)
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated state status = %d, want 401", unauth.StatusCode)
	}
}
