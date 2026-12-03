package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/swarm-project/swarm/internal/api"
	"github.com/swarm-project/swarm/internal/coordinator"
	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/util"
	"github.com/swarm-project/swarm/internal/verification"
	"github.com/swarm-project/swarm/internal/workloads"
)

type createdSession struct {
	ID               string `json:"id"`
	Code             string `json:"code"`
	HostToken        string `json:"hostToken"`
	ParticipantToken string `json:"participantToken"`
}

type jobInfo struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	TotalTasks  int    `json:"totalTasks"`
	WorkloadID  string `json:"workloadId"`
	Scheduler   string `json:"scheduler"`
	CreatedAt   string `json:"createdAt"`
	CompletedAt string `json:"completedAt"`
	Output      struct {
		Width         int    `json:"width"`
		Height        int    `json:"height"`
		Format        string `json:"format"`
		Source        string `json:"source"`
		Filter        string `json:"filter"`
		Data          string `json:"data"`
		TilesAccepted int    `json:"tilesAccepted"`
		TilesTotal    int    `json:"tilesTotal"`
	} `json:"output"`
}

type uploadedImage struct {
	InputHash string `json:"inputHash"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Bytes     int    `json:"bytes"`
}

type eventRecord struct {
	Type     string `json:"type"`
	JobID    string `json:"jobId"`
	WorkerID string `json:"workerId"`
}

type metricRecord struct {
	JobID         string         `json:"jobId"`
	WallClockMs   float64        `json:"wallClockMs"`
	ResultMsTotal float64        `json:"resultMsTotal"`
	UnitsVerified int            `json:"unitsVerified"`
	Mismatches    int            `json:"mismatches"`
	Recoveries    int            `json:"recoveries"`
	WorkerTasks   map[string]int `json:"workerTasks"`
}

type snapshot struct {
	StateURL string `json:"-"`
	Workers  []struct {
		ID     string `json:"id"`
		Status string `json:"status"`
		Label  string `json:"label"`
	} `json:"workers"`
	Jobs  []jobInfo `json:"jobs"`
	Tasks []struct {
		ID            string `json:"id"`
		State         string `json:"state"`
		WorkerID      string `json:"workerId"`
		ReassignCount int    `json:"reassignCount"`
	} `json:"tasks"`
	Events  []eventRecord  `json:"events"`
	Metrics []metricRecord `json:"metrics"`
}

type resultRecord struct {
	Data     string `json:"data"`
	Metadata struct {
		WorkerID string          `json:"workerId"`
		Params   json.RawMessage `json:"params"`
	} `json:"metadata"`
}

func newTestServer(t *testing.T) (*httptest.Server, *coordinator.Coordinator) {
	t.Helper()
	cfg := coordinator.DefaultConfig()
	cfg.Verification = verification.Sampled
	cfg.HeartbeatTimeout = 5 * time.Second
	cfg.LeaseTimeout = 3 * time.Second
	cfg.StaticDir = t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := coordinator.New(cfg, log)
	ctx, cancel := context.WithCancel(context.Background())
	c.Start(ctx)
	srv := httptest.NewServer(api.NewServer(api.Config{
		Coordinator: c, StaticDir: cfg.StaticDir,
		Addr: "127.0.0.1:0", Version: "test",
	}).Handler())
	t.Cleanup(func() {
		srv.Close()
		c.Stop()
		cancel()
	})
	return srv, c
}

func request(t *testing.T, client *http.Client, method, url string, body any, headers map[string]string) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func decodeResponse[T any](t *testing.T, res *http.Response) T {
	t.Helper()
	defer res.Body.Close()
	var out T
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return out
}

func createSession(t *testing.T, client *http.Client, baseURL string) createdSession {
	t.Helper()
	res := request(t, client, http.MethodPost, baseURL+"/api/sessions", map[string]string{"label": "integration"}, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create session status %d", res.StatusCode)
	}
	return decodeResponse[createdSession](t, res)
}

type testWorker struct {
	conn       *websocket.Conn
	label      string
	workerID   string
	cancel     context.CancelFunc
	respond    bool
	sendMu     sync.Mutex
	assignedCh chan protocol.TaskAssignPayload
	inbox      chan *protocol.Message
	errCh      chan error
}

func (w *testWorker) send(msg protocol.Message) error {
	w.sendMu.Lock()
	defer w.sendMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return w.conn.Write(ctx, websocket.MessageText, b)
}

func readEnvelope(ctx context.Context, conn *websocket.Conn) (*protocol.Message, error) {
	typ, data, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageText {
		return nil, fmt.Errorf("unexpected websocket frame type %d", typ)
	}
	return protocol.Decode(data, 4<<20)
}

func waitType(ctx context.Context, conn *websocket.Conn, typ string, accept func(*protocol.Message) bool) (*protocol.Message, error) {
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		msg, err := readEnvelope(deadline, conn)
		if err != nil {
			return nil, err
		}
		if msg.Type == typ && (accept == nil || accept(msg)) {
			return msg, nil
		}
	}
}

func startWorker(t *testing.T, ctx context.Context, baseURL string, sess createdSession, label, instanceID string, respond bool) *testWorker {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(baseURL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"swarm.v1"}})
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	w := &testWorker{
		conn: conn, label: label, respond: respond,
		assignedCh: make(chan protocol.TaskAssignPayload, 32),
		inbox:      make(chan *protocol.Message, 64),
		errCh:      make(chan error, 16),
	}
	workerCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel

	if err := w.send(protocol.New(protocol.Hello, util.RandomHex(6), sess.Code, protocol.HelloPayload{
		Role: "participant", Code: sess.Code, Token: sess.ParticipantToken,
		Label: label, Client: "swarm-go-integration/1",
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := waitType(ctx, conn, protocol.JoinAccepted, func(m *protocol.Message) bool {
		var p protocol.JoinAcceptedPayload
		return m.PayloadInto(&p) == nil && p.WorkerID == ""
	}); err != nil {
		t.Fatalf("initial JOIN_ACCEPTED: %v", err)
	}
	if err := w.send(protocol.New(protocol.WorkerRegister, util.RandomHex(6), "", protocol.WorkerRegisterPayload{
		Label: label, Credential: sess.ParticipantToken, InstanceID: instanceID,
		Capabilities: protocol.CapabilitiesPayload{
			LogicalConcurrency: 4, Kernels: []string{"mandelbrot.v1", "montecarlo.v1", "image.filter.v1", "image.filter.v2"},
			Wasm: true, ResourceProfile: "balanced", MaxWorkers: 4,
		},
	})); err != nil {
		t.Fatal(err)
	}
	accepted, err := waitType(ctx, conn, protocol.JoinAccepted, func(m *protocol.Message) bool {
		var p protocol.JoinAcceptedPayload
		return m.PayloadInto(&p) == nil && p.WorkerID != ""
	})
	if err != nil {
		t.Fatalf("worker JOIN_ACCEPTED: %v", err)
	}
	var joined protocol.JoinAcceptedPayload
	if err := accepted.PayloadInto(&joined); err != nil {
		t.Fatal(err)
	}
	w.workerID = joined.WorkerID

	for _, msg := range []protocol.Message{
		protocol.New(protocol.Capabilities, util.RandomHex(6), joined.SessionID, protocol.CapabilitiesPayload{
			LogicalConcurrency: 4, Kernels: []string{"mandelbrot.v1", "montecarlo.v1", "image.filter.v1", "image.filter.v2"},
			Wasm: true, ResourceProfile: "balanced", MaxWorkers: 4,
		}),
		protocol.New(protocol.BenchmarkResult, util.RandomHex(6), joined.SessionID, protocol.BenchmarkResultPayload{
			Kernel: "mandelbrot.v1", DurationMs: 2, Operations: 2000, Throughput: 1_000_000,
		}),
		protocol.New(protocol.WorkerReady, util.RandomHex(6), joined.SessionID, protocol.WorkerReadyPayload{Ready: true}),
	} {
		if err := w.send(msg); err != nil {
			t.Fatal(err)
		}
	}

	go w.run(workerCtx)
	t.Cleanup(func() {
		cancel()
		_ = conn.Close(websocket.StatusNormalClosure, "test done")
	})
	return w
}

func (w *testWorker) run(ctx context.Context) {
	go func() {
		requestTicker := time.NewTicker(100 * time.Millisecond)
		heartbeatTicker := time.NewTicker(2 * time.Second)
		defer requestTicker.Stop()
		defer heartbeatTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-requestTicker.C:
				err := w.send(protocol.New(protocol.RequestTask, util.RandomHex(6), "", protocol.RequestTaskPayload{
					WorkerID: w.workerID, Capacity: 4,
				}))
				if err != nil {
					w.errCh <- err
					return
				}
			case <-heartbeatTicker.C:
				err := w.send(protocol.New(protocol.Heartbeat, util.RandomHex(6), "", protocol.HeartbeatPayload{
					Timestamp: time.Now().UnixMilli(), InFlight: 0,
				}))
				if err != nil {
					w.errCh <- err
					return
				}
			}
		}
	}()

	for {
		msg, err := readEnvelope(ctx, w.conn)
		if err != nil {
			select {
			case w.errCh <- err:
			default:
			}
			return
		}
		if msg.Type != protocol.TaskAssign {
			select {
			case w.inbox <- msg:
			default:
			}
			continue
		}
		var assign protocol.TaskAssignPayload
		if err := msg.PayloadInto(&assign); err != nil {
			w.errCh <- err
			return
		}
		w.assignedCh <- assign
		if !w.respond {
			continue
		}
		spec := workloads.TaskSpec{ID: assign.TaskID, Params: assign.Params, Kind: assign.Kind}
		var data []byte
		switch assign.WorkloadID {
		case "mandelbrot":
			data, err = workloads.NewMandelbrot().RenderTile(spec)
		case "batch-image":
			data, err = workloads.NewBatchImage().RenderTile(spec)
		default:
			err = fmt.Errorf("unsupported integration workload %q", assign.WorkloadID)
		}
		if err != nil {
			w.errCh <- err
			return
		}
		_ = w.send(protocol.New(protocol.TaskStarted, util.RandomHex(6), assign.JobID, protocol.TaskStartedPayload{
			TaskID: assign.TaskID, JobID: assign.JobID, LeaseID: assign.LeaseID,
		}))
		_ = w.send(protocol.New(protocol.TaskResult, util.RandomHex(6), assign.JobID, protocol.TaskResultPayload{
			TaskID: assign.TaskID, JobID: assign.JobID, LeaseID: assign.LeaseID,
			Data:      base64.StdEncoding.EncodeToString(data),
			Checksum:  strconv.FormatUint(util.Checksum64(data), 10),
			ComputeMs: 4, Bytes: len(data),
		}))
	}
}

func getSnapshot(t *testing.T, client *http.Client, baseURL string, sess createdSession) snapshot {
	t.Helper()
	res := request(t, client, http.MethodGet, baseURL+"/api/sessions/"+sess.Code+"/state", nil, map[string]string{
		"X-Swarm-Host-Token": sess.HostToken,
	})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("state status %d", res.StatusCode)
	}
	out := decodeResponse[snapshot](t, res)
	out.StateURL = baseURL + "/api/sessions/" + sess.Code + "/state"
	return out
}

func waitSnapshot(t *testing.T, client *http.Client, baseURL string, sess createdSession, check func(snapshot) bool) snapshot {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		snap := getSnapshot(t, client, baseURL, sess)
		if check(snap) {
			return snap
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("snapshot condition timed out")
	return snapshot{}
}

func TestShortInviteRedirectsToParticipantJoin(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res := request(t, client, http.MethodPost, srv.URL+"/api/sessions", map[string]any{"label": "short link"}, nil)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("create session status = %d", res.StatusCode)
	}
	created := decodeResponse[struct {
		Code           string `json:"code"`
		InviteURL      string `json:"inviteURL"`
		ShortInviteURL string `json:"shortInviteURL"`
	}](t, res)
	short, err := url.Parse(created.ShortInviteURL)
	if err != nil || !strings.HasPrefix(short.Path, "/j/") || len(created.ShortInviteURL) >= len(created.InviteURL) {
		t.Fatal("expected a shorter /j/ invite")
	}
	long, err := url.Parse(created.InviteURL)
	if err != nil {
		t.Fatal(err)
	}
	res = request(t, client, http.MethodGet, srv.URL+short.Path, nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != long.RequestURI() || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("short invite did not redirect to the participant join URL")
	}
	res = request(t, client, http.MethodGet, srv.URL+"/j/"+created.Code, nil, nil)
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatal("public room code must not grant participant access")
	}
}

func TestLiveWorkerEventHasPublishedMetadata(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess := createSession(t, client, srv.URL)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"swarm.v1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	host := &testWorker{conn: conn}
	if err := host.send(protocol.New(protocol.Hello, "host-hello", "", protocol.HelloPayload{
		Role: "host", SessionID: sess.ID, Token: sess.HostToken, Client: "test",
	})); err != nil {
		t.Fatal(err)
	}
	if _, err := waitType(ctx, conn, protocol.JoinAccepted, nil); err != nil {
		t.Fatal(err)
	}
	startWorker(t, ctx, srv.URL, sess, "Event worker", "live-event-worker", true)

	var payload struct{ Event events.Event }
	if _, err := waitType(ctx, conn, protocol.ClusterEvent, func(message *protocol.Message) bool {
		return message.PayloadInto(&payload) == nil && payload.Event.Type == events.WorkerReady
	}); err != nil {
		t.Fatal(err)
	}
	if payload.Event.Seq == 0 || payload.Event.Timestamp == 0 {
		t.Fatalf("worker ready event was broadcast before metadata was assigned: %+v", payload.Event)
	}
}

func TestDistributedJobExecutesAcrossTwoWorkers(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess := createSession(t, client, srv.URL)

	w1 := startWorker(t, ctx, srv.URL, sess, "Alpha", "integration-alpha", true)
	w2 := startWorker(t, ctx, srv.URL, sess, "Bravo", "integration-bravo", true)
	waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		ready := 0
		for _, w := range s.Workers {
			if w.Status == "READY" {
				ready++
			}
		}
		return ready == 2
	})

	res := request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "mandelbrot", "scheduler": "roundrobin", "mode": "distributed",
		"verification": "sampled", "label": "integration job",
		"config": map[string]any{
			"width": 64, "height": 64, "maxIter": 32, "zoom": 1,
			"centerX": -0.5, "centerY": 0, "tileSize": 32, "palette": "viridis",
		},
	}, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("submit job status %d", res.StatusCode)
	}
	job := decodeResponse[jobInfo](t, res)
	if job.ID == "" || job.TotalTasks != 4 {
		t.Fatalf("unexpected job: %+v", job)
	}

	snap := waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].ID == job.ID && s.Jobs[0].State == "COMPLETED"
	})
	if len(snap.Events) == 0 {
		t.Fatal("expected coordinator events")
	}
	assigned := map[string]bool{}
	started := false
	reassigned := false
	for _, e := range snap.Events {
		if e.JobID == job.ID && e.Type == "task.assigned" {
			assigned[e.WorkerID] = true
		}
		if e.JobID == job.ID && e.Type == "task.started" {
			started = true
		}
		if e.JobID == job.ID && e.Type == "task.reassigned" {
			reassigned = true
		}
	}
	if len(assigned) != 2 {
		t.Fatalf("expected two contributing workers, got %v", assigned)
	}
	if !started || reassigned {
		t.Fatalf("started=%v reassigned=%v", started, reassigned)
	}
	if len(snap.Metrics) != 1 {
		t.Fatalf("expected one metric record, got %d", len(snap.Metrics))
	}
	metric := snap.Metrics[0]
	if metric.Mismatches != 0 || metric.UnitsVerified == 0 || len(metric.WorkerTasks) != 2 {
		t.Fatalf("unexpected metric: %+v", metric)
	}
	if metric.ResultMsTotal < 0 || metric.ResultMsTotal > 5000 {
		t.Fatalf("implausible result-transfer time %f ms", metric.ResultMsTotal)
	}

	res = request(t, client, http.MethodGet, srv.URL+"/api/jobs/"+job.ID+"/results", nil, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("results status %d", res.StatusCode)
	}
	results := decodeResponse[map[string]resultRecord](t, res)
	if len(results) != 4 {
		t.Fatalf("expected 4 accepted results, got %d", len(results))
	}
	workers := map[string]bool{}
	for _, r := range results {
		workers[r.Metadata.WorkerID] = true
		raw, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil || len(raw) != 32*32*4 {
			t.Fatalf("invalid tile data: len=%d err=%v", len(raw), err)
		}
	}
	if len(workers) != 2 {
		t.Fatalf("results came from %d workers, want 2", len(workers))
	}
	if len(w1.assignedCh)+len(w2.assignedCh) != 4 {
		t.Fatalf("workers received %d assignments, want 4", len(w1.assignedCh)+len(w2.assignedCh))
	}

	res = request(t, client, http.MethodGet, srv.URL+"/api/jobs/"+job.ID+"/report?format=csv", nil, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("report status %d", res.StatusCode)
	}
	reportBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	res.Body.Close()
	if !strings.Contains(string(reportBody), "wallClockMs") || !strings.Contains(string(reportBody), job.ID) {
		t.Fatalf("unexpected report: %s", reportBody)
	}
}

func TestWorkerLossReassignsLeaseAndCompletesJob(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess := createSession(t, client, srv.URL)

	// The stalled worker accepts a lease but never returns a result. Closing it
	// forces the coordinator to invalidate the lease and hand the work back.
	stalled := startWorker(t, ctx, srv.URL, sess, "Stalled", "integration-stalled", false)
	survivor := startWorker(t, ctx, srv.URL, sess, "Survivor", "integration-survivor", true)
	waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		ready := 0
		for _, w := range s.Workers {
			if w.Status == "READY" {
				ready++
			}
		}
		return ready == 2
	})

	res := request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "mandelbrot", "scheduler": "roundrobin", "mode": "distributed",
		"verification": "sampled",
		"config": map[string]any{
			"width": 128, "height": 64, "maxIter": 32, "zoom": 1,
			"centerX": -0.5, "centerY": 0, "tileSize": 32, "palette": "viridis",
		},
	}, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("submit job status %d", res.StatusCode)
	}
	job := decodeResponse[jobInfo](t, res)
	if job.TotalTasks != 8 {
		t.Fatalf("expected 8 tasks, got %d", job.TotalTasks)
	}

	select {
	case <-stalled.assignedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("stalled worker never received a lease")
	}
	if err := stalled.conn.Close(websocket.StatusGoingAway, "simulated crash"); err != nil {
		t.Fatal(err)
	}

	snap := waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		if len(s.Jobs) != 1 || s.Jobs[0].State != "COMPLETED" {
			return false
		}
		for _, e := range s.Events {
			if e.JobID == job.ID && e.Type == "task.reassigned" {
				return true
			}
		}
		return false
	})
	if len(snap.Tasks) != 8 {
		t.Fatalf("expected 8 tasks, got %d", len(snap.Tasks))
	}
	reassigned := 0
	for _, task := range snap.Tasks {
		if task.State != "COMPLETED" {
			t.Fatalf("task %s is %s", task.ID, task.State)
		}
		reassigned += task.ReassignCount
	}
	if reassigned < 1 {
		t.Fatal("no task was reassigned after worker loss")
	}
	if len(survivor.assignedCh) < 1 {
		t.Fatal("surviving worker did not receive recovered work")
	}
	if len(snap.Metrics) != 1 || snap.Metrics[0].Recoveries < 1 {
		t.Fatalf("recovery was not measured: %+v", snap.Metrics)
	}
}

func uploadImage(t *testing.T, client *http.Client, baseURL, code, token string, data []byte) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, baseURL+"/api/sessions/"+code+"/image", bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "image/png")
	if token != "" {
		req.Header.Set("X-Swarm-Host-Token", token)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestUploadedImageJobExecutesAcrossTwoWorkers(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess := createSession(t, client, srv.URL)

	w1 := startWorker(t, ctx, srv.URL, sess, "Upload Alpha", "integration-upload-alpha", true)
	w2 := startWorker(t, ctx, srv.URL, sess, "Upload Bravo", "integration-upload-bravo", true)
	waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		ready := 0
		for _, w := range s.Workers {
			if w.Status == "READY" {
				ready++
			}
		}
		return ready == 2
	})

	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 40, G: 80, B: 120, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := encoded.Bytes()

	if res := uploadImage(t, client, srv.URL, sess.Code, "", pngBytes); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorised upload status = %d, want 401", res.StatusCode)
	} else {
		res.Body.Close()
	}
	res := uploadImage(t, client, srv.URL, sess.Code, sess.HostToken, pngBytes)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("upload status = %d, want 201", res.StatusCode)
	}
	uploaded := decodeResponse[uploadedImage](t, res)
	if len(uploaded.InputHash) != 64 || uploaded.Width != 64 || uploaded.Height != 64 || uploaded.Bytes != 64*64*4 {
		t.Fatalf("unexpected upload response: %+v", uploaded)
	}

	// An uploaded image is scoped to the session that owns it.
	other := createSession(t, client, srv.URL)
	scoped := request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+other.Code+"/jobs", map[string]any{
		"workloadId": "batch-image", "scheduler": "roundrobin", "mode": "distributed",
		"verification": "sampled",
		"config": map[string]any{
			"width": 64, "height": 64, "tileSize": 32, "seed": 7,
			"source": "upload", "filter": "invert", "inputHash": uploaded.InputHash,
		},
	}, map[string]string{"X-Swarm-Host-Token": other.HostToken})
	if scoped.StatusCode != http.StatusBadRequest {
		t.Fatalf("cross-session upload status = %d, want 400", scoped.StatusCode)
	}
	scoped.Body.Close()

	res = request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "batch-image", "scheduler": "roundrobin", "mode": "distributed",
		"verification": "sampled", "label": "uploaded image integration",
		"config": map[string]any{
			"width": 64, "height": 64, "tileSize": 32, "seed": 7,
			"source": "upload", "filter": "invert", "inputHash": uploaded.InputHash,
		},
	}, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("submit upload job status %d", res.StatusCode)
	}
	job := decodeResponse[jobInfo](t, res)
	if job.TotalTasks != 4 {
		t.Fatalf("upload job tasks = %d, want 4", job.TotalTasks)
	}

	snap := waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].ID == job.ID && s.Jobs[0].State == "COMPLETED"
	})
	if len(snap.Metrics) != 1 || snap.Metrics[0].Mismatches != 0 || snap.Metrics[0].UnitsVerified == 0 {
		t.Fatalf("unexpected upload metrics: %+v", snap.Metrics)
	}
	if len(w1.assignedCh)+len(w2.assignedCh) != 4 {
		t.Fatalf("workers received %d upload assignments, want 4", len(w1.assignedCh)+len(w2.assignedCh))
	}

	completed := snap.Jobs[0]
	if completed.Output.Source != "upload" || completed.Output.Filter != "invert" ||
		completed.Output.Width != 64 || completed.Output.Height != 64 {
		t.Fatalf("unexpected upload output metadata: %+v", completed.Output)
	}
	pixels, err := base64.StdEncoding.DecodeString(completed.Output.Data)
	if err != nil || len(pixels) != 64*64*4 {
		t.Fatalf("invalid reconstructed upload: len=%d err=%v", len(pixels), err)
	}
	for i := 0; i < len(pixels); i += 4 {
		if pixels[i] != 215 || pixels[i+1] != 175 || pixels[i+2] != 135 || pixels[i+3] != 255 {
			t.Fatalf("inverted pixel %d = %v, want (215,175,135,255)", i/4, pixels[i:i+4])
		}
	}
}

func TestBatchImageJobExecutesAcrossTwoWorkers(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	sess := createSession(t, client, srv.URL)

	w1 := startWorker(t, ctx, srv.URL, sess, "Image Alpha", "integration-image-alpha", true)
	w2 := startWorker(t, ctx, srv.URL, sess, "Image Bravo", "integration-image-bravo", true)
	waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		ready := 0
		for _, w := range s.Workers {
			if w.Status == "READY" {
				ready++
			}
		}
		return ready == 2
	})

	res := request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "batch-image", "scheduler": "roundrobin", "mode": "distributed",
		"verification": "sampled", "label": "batch image integration",
		"config": map[string]any{
			"width": 128, "height": 128, "tileSize": 64, "seed": 7,
			"source": "checker", "filter": "blur",
		},
	}, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("submit job status %d", res.StatusCode)
	}
	job := decodeResponse[jobInfo](t, res)
	if job.ID == "" || job.TotalTasks != 4 {
		t.Fatalf("unexpected job: %+v", job)
	}

	snap := waitSnapshot(t, client, srv.URL, sess, func(s snapshot) bool {
		return len(s.Jobs) == 1 && s.Jobs[0].ID == job.ID && s.Jobs[0].State == "COMPLETED"
	})
	if len(snap.Metrics) != 1 || snap.Metrics[0].Mismatches != 0 || snap.Metrics[0].UnitsVerified == 0 {
		t.Fatalf("unexpected metrics: %+v", snap.Metrics)
	}
	assigned := map[string]bool{}
	for _, e := range snap.Events {
		if e.JobID == job.ID && e.Type == "task.assigned" {
			assigned[e.WorkerID] = true
		}
	}
	if len(assigned) != 2 {
		t.Fatalf("expected two contributing workers, got %v", assigned)
	}
	if len(w1.assignedCh)+len(w2.assignedCh) != 4 {
		t.Fatalf("workers received %d assignments, want 4", len(w1.assignedCh)+len(w2.assignedCh))
	}

	res = request(t, client, http.MethodGet, srv.URL+"/api/jobs/"+job.ID+"/results", nil, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("results status %d", res.StatusCode)
	}
	results := decodeResponse[map[string]resultRecord](t, res)
	if len(results) != 4 {
		t.Fatalf("expected 4 accepted results, got %d", len(results))
	}
	workers := map[string]bool{}
	for _, r := range results {
		workers[r.Metadata.WorkerID] = true
		raw, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil || len(raw) != 64*64*4 {
			t.Fatalf("invalid filtered tile: len=%d err=%v", len(raw), err)
		}
	}
	if len(workers) != 2 {
		t.Fatalf("results came from %d workers, want 2", len(workers))
	}

	completed := snap.Jobs[0]
	if completed.Output.Format != "rgba8" || completed.Output.Width != 128 || completed.Output.Height != 128 {
		t.Fatalf("unexpected output metadata: %+v", completed.Output)
	}
	if completed.Output.Source != "checker" || completed.Output.Filter != "blur" {
		t.Fatalf("unexpected output workload fields: %+v", completed.Output)
	}
	image, err := base64.StdEncoding.DecodeString(completed.Output.Data)
	if err != nil || len(image) != 128*128*4 {
		t.Fatalf("invalid reconstructed image: len=%d err=%v", len(image), err)
	}
	if completed.Output.TilesAccepted != 4 || completed.Output.TilesTotal != 4 {
		t.Fatalf("unexpected tile counts: %+v", completed.Output)
	}

	res = request(t, client, http.MethodGet, srv.URL+"/api/jobs/"+job.ID+"/report?format=csv", nil, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("report status %d", res.StatusCode)
	}
	reportBody, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	res.Body.Close()
	if !strings.Contains(string(reportBody), job.ID) {
		t.Fatalf("report does not reference job: %s", reportBody)
	}
}

func TestRepeatedHelloAndRegistrationCannotChangeWorkerIdentity(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	sess := createSession(t, client, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{Subprotocols: []string{"swarm.v1"}})
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "test done")
	send := func(msg protocol.Message) {
		t.Helper()
		raw, err := json.Marshal(msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
	}

	send(protocol.New(protocol.Hello, util.RandomHex(6), sess.Code, protocol.HelloPayload{
		Role: "participant", Code: sess.Code, Token: sess.ParticipantToken,
		Label: "first", Client: "test",
	}))
	accepted, err := waitType(ctx, conn, protocol.JoinAccepted, nil)
	if err != nil {
		t.Fatalf("initial HELLO: %v", err)
	}
	var firstHello protocol.JoinAcceptedPayload
	if err := accepted.PayloadInto(&firstHello); err != nil || firstHello.Role != "participant" {
		t.Fatalf("unexpected first HELLO acceptance: %+v err=%v", firstHello, err)
	}

	send(protocol.New(protocol.Hello, util.RandomHex(6), sess.Code, protocol.HelloPayload{
		Role: "host", SessionID: sess.ID, Token: sess.HostToken, Client: "test",
	}))
	errMsg, err := waitType(ctx, conn, protocol.Error, func(m *protocol.Message) bool {
		var p protocol.ErrorPayload
		return m.PayloadInto(&p) == nil && p.Code == "ALREADY_AUTHENTICATED"
	})
	if err != nil {
		t.Fatalf("repeat HELLO was not rejected: %v", err)
	}
	var errPayload protocol.ErrorPayload
	if err := errMsg.PayloadInto(&errPayload); err != nil {
		t.Fatal(err)
	}

	register := protocol.WorkerRegisterPayload{
		Label: "first", Credential: sess.ParticipantToken, InstanceID: "instance-first",
		Capabilities: protocol.CapabilitiesPayload{
			LogicalConcurrency: 2, Kernels: []string{"mandelbrot.v1"},
			Wasm: true, ResourceProfile: "balanced", MaxWorkers: 2,
		},
	}
	send(protocol.New(protocol.WorkerRegister, util.RandomHex(6), "", register))
	joined, err := waitType(ctx, conn, protocol.JoinAccepted, func(m *protocol.Message) bool {
		var p protocol.JoinAcceptedPayload
		return m.PayloadInto(&p) == nil && p.WorkerID != ""
	})
	if err != nil {
		t.Fatalf("worker registration: %v", err)
	}
	var joinedPayload protocol.JoinAcceptedPayload
	if err := joined.PayloadInto(&joinedPayload); err != nil {
		t.Fatal(err)
	}

	register.InstanceID = "instance-second"
	register.Label = "second"
	send(protocol.New(protocol.WorkerRegister, util.RandomHex(6), "", register))
	errMsg, err = waitType(ctx, conn, protocol.Error, func(m *protocol.Message) bool {
		var p protocol.ErrorPayload
		return m.PayloadInto(&p) == nil && p.Code == "ALREADY_REGISTERED"
	})
	if err != nil {
		t.Fatalf("repeat registration was not rejected: %v", err)
	}

	snap := decodeResponse[snapshot](t, request(t, client, http.MethodGet,
		srv.URL+"/api/sessions/"+sess.Code+"/state", nil,
		map[string]string{"X-Swarm-Host-Token": sess.HostToken}))
	if len(snap.Workers) != 1 || snap.Workers[0].ID != joinedPayload.WorkerID || snap.Workers[0].Label != "first" {
		t.Fatalf("worker identity changed after repeat registration: %+v", snap.Workers)
	}
}

func TestRESTRejectsCrossRoleCredentials(t *testing.T) {
	srv, _ := newTestServer(t)
	client := &http.Client{Timeout: 10 * time.Second}
	sess := createSession(t, client, srv.URL)

	res := request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "mandelbrot", "config": map[string]any{},
		"scheduler": "pull", "mode": "distributed",
	}, map[string]string{"X-Swarm-Host-Token": sess.ParticipantToken})
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("participant token as host token returned %d", res.StatusCode)
	}

	res = request(t, client, http.MethodPost, srv.URL+"/api/sessions/"+sess.Code+"/jobs", map[string]any{
		"workloadId": "unknown", "config": map[string]any{},
		"scheduler": "pull", "mode": "distributed",
	}, map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown workload returned %d", res.StatusCode)
	}
}
