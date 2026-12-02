// Package cluster tracks participant workers, their advertised capabilities,
// measured throughput and liveness. The coordinator is the only writer of this
// state; the registry itself is safe for concurrent reads by API handlers.
package cluster

import (
	"errors"
	"sync"
	"time"

	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/util"
)

// Worker status values. "benchmarking" precedes "ready" and prevents task
// assignment until a bounded calibration has completed.
const (
	Connecting   = "CONNECTING"
	Benchmarking = "BENCHMARKING"
	Ready        = "READY"
	Paused       = "PAUSED"
	Disconnected = "DISCONNECTED"
)

// Capabilities describes only non-sensitive, useful scheduling signals.
// navigator.hardwareConcurrency is an estimate and is never treated as an
// authoritative physical CPU description.
type Capabilities struct {
	LogicalConcurrency int      `json:"logicalConcurrency"`
	Kernels            []string `json:"kernels"`
	Wasm               bool     `json:"wasm"`
	ResourceProfile    string   `json:"resourceProfile"`
	MaxWorkers         int      `json:"maxWorkers"`
}

type Worker struct {
	ID              string            `json:"id"`
	SessionID       string            `json:"sessionId"`
	InstanceID      string            `json:"-"`
	Label           string            `json:"label"`
	Credential      string            `json:"-"`
	ConnectionID    string            `json:"-"` // transport client ID that currently owns this worker
	Status          string            `json:"status"`
	Capabilities    Capabilities      `json:"capabilities"`
	CalibrationMs   float64           `json:"calibrationMs"`
	MeasuredOpsPerS float64           `json:"measuredOpsPerSecond"`
	ThroughputEWMA  float64           `json:"throughputEwma"`
	RTTMs           float64           `json:"rttMs"`
	SlotsUsed       int               `json:"slotsUsed"`
	InFlight        map[string]string `json:"-"` // leaseID -> taskID
	CompletedTasks  int64             `json:"completedTasks"`
	WorkUnits       float64           `json:"workUnits"`
	LastHeartbeat   time.Time         `json:"lastHeartbeat"`
	ConnectedAt     time.Time         `json:"connectedAt"`
	DisconnectedAt  time.Time         `json:"disconnectedAt,omitempty"`
	PausePolicy     string            `json:"pausePolicy,omitempty"`
	ReconnectCount  int               `json:"reconnectCount"`
}

func (w *Worker) SlotsTotal() int {
	if w.Capabilities.MaxWorkers < 1 {
		return 1
	}
	return w.Capabilities.MaxWorkers
}

func (w *Worker) SlotsFree() int {
	free := w.SlotsTotal() - w.SlotsUsed
	if free < 0 {
		return 0
	}
	return free
}

func (w *Worker) InFlightCount() int {
	return len(w.InFlight)
}

func (w *Worker) Supports(kernel string) bool {
	for _, k := range w.Capabilities.Kernels {
		if k == kernel {
			return true
		}
	}
	return false
}

// UpdateThroughput applies an exponentially weighted moving average to actual
// completed-task throughput. Alpha is deliberately modest so one anomalous task
// cannot dominate the schedule.
func (w *Worker) UpdateThroughput(observed float64, alpha float64) {
	if observed <= 0 {
		return
	}
	if alpha <= 0 || alpha > 1 {
		alpha = 0.25
	}
	if w.ThroughputEWMA <= 0 {
		w.ThroughputEWMA = observed
		return
	}
	w.ThroughputEWMA = alpha*observed + (1-alpha)*w.ThroughputEWMA
}

// UpdateThroughput is the registry-locked entry point for observed task
// throughput. Snapshot readers never observe a partially updated EWMA.
func (r *Registry) UpdateThroughput(id string, observed, alpha float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok {
		return errors.New("unknown worker")
	}
	w.UpdateThroughput(observed, alpha)
	return nil
}

type Registry struct {
	mu         sync.RWMutex
	byID       map[string]*Worker
	byInstance map[string]string   // credential + instance ID -> worker ID
	bySession  map[string][]string // worker IDs in registration order
}

func NewRegistry() *Registry {
	return &Registry{
		byID:       make(map[string]*Worker),
		byInstance: make(map[string]string),
		bySession:  make(map[string][]string),
	}
}

// Register creates or reconciles one browser worker. The room credential
// authorises participation; the per-browser instance ID distinguishes two
// devices that were invited with the same URL. On reconnection the same
// instance ID is required so disconnected leases can be recovered safely.
func (r *Registry) Register(sessionID, label, credential, instanceID, connectionID string, caps protocol.CapabilitiesPayload) (*Worker, bool, error) {
	if credential == "" {
		return nil, false, errors.New("missing worker credential")
	}
	if instanceID == "" || len(instanceID) > 128 {
		return nil, false, errors.New("invalid worker instance id")
	}
	if connectionID == "" {
		return nil, false, errors.New("missing connection id")
	}
	maxWorkers := caps.MaxWorkers
	if maxWorkers < 1 || maxWorkers > 16 {
		return nil, false, errors.New("maxWorkers must be between 1 and 16")
	}
	if caps.LogicalConcurrency < 1 || caps.LogicalConcurrency > 512 {
		return nil, false, errors.New("invalid logicalConcurrency")
	}
	if len(caps.Kernels) == 0 || len(caps.Kernels) > 16 {
		return nil, false, errors.New("invalid kernel list")
	}
	profile := caps.ResourceProfile
	switch profile {
	case "low", "balanced", "high", "custom":
	default:
		return nil, false, errors.New("invalid resource profile")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	key := credential + "|" + instanceID
	if id, ok := r.byInstance[key]; ok {
		w := r.byID[id]
		if w == nil || w.SessionID != sessionID {
			return nil, false, errors.New("credential belongs to another session")
		}
		// An active registration owns the worker identity until its socket
		// closes or times out. A second live socket must not silently take over
		// the same worker and strand the first socket's leases.
		if w.Status != Disconnected {
			return nil, false, errors.New("worker instance already connected")
		}
		reconnected := true
		w.Status = Connecting
		w.ConnectionID = connectionID
		w.Label = label
		w.Capabilities = Capabilities{
			LogicalConcurrency: caps.LogicalConcurrency,
			Kernels:            append([]string(nil), caps.Kernels...),
			Wasm:               caps.Wasm,
			ResourceProfile:    profile,
			MaxWorkers:         maxWorkers,
		}
		w.LastHeartbeat = time.Now()
		w.ConnectedAt = time.Now()
		if reconnected {
			w.ReconnectCount++
		}
		return w, reconnected, nil
	}

	w := &Worker{
		ID:           util.RandomHex(10),
		SessionID:    sessionID,
		InstanceID:   instanceID,
		Label:        label,
		Credential:   credential,
		ConnectionID: connectionID,
		Status:       Connecting,
		Capabilities: Capabilities{
			LogicalConcurrency: caps.LogicalConcurrency,
			Kernels:            append([]string(nil), caps.Kernels...),
			Wasm:               caps.Wasm,
			ResourceProfile:    profile,
			MaxWorkers:         maxWorkers,
		},
		InFlight:      make(map[string]string),
		LastHeartbeat: time.Now(),
		ConnectedAt:   time.Now(),
	}
	r.byID[w.ID] = w
	r.byInstance[key] = w.ID
	r.bySession[sessionID] = append(r.bySession[sessionID], w.ID)
	return w, false, nil
}

func (r *Registry) ByID(id string) (*Worker, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	w, ok := r.byID[id]
	return w, ok
}

func (r *Registry) ByInstance(credential, instanceID string) (*Worker, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	id, ok := r.byInstance[credential+"|"+instanceID]
	if !ok {
		return nil, false
	}
	w, ok := r.byID[id]
	return w, ok
}

// OwnedBy reports whether connectionID is the exclusive live owner of workerID.
// Messages from superseded sockets and late close callbacks are ignored.
func (r *Registry) OwnedBy(workerID, connectionID string) bool {
	if workerID == "" || connectionID == "" {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	w, ok := r.byID[workerID]
	return ok && w.ConnectionID == connectionID
}

func (r *Registry) List(sessionID string) []Worker {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := r.bySession[sessionID]
	out := make([]Worker, 0, len(ids))
	for _, id := range ids {
		if w := r.byID[id]; w != nil {
			copy := *w
			copy.InFlight = make(map[string]string, len(w.InFlight))
			for k, v := range w.InFlight {
				copy.InFlight[k] = v
			}
			out = append(out, copy)
		}
	}
	return out
}

// MarkDisconnected is called by the coordinator after it has already expired
// the worker's leases. It returns the lease IDs that were still in flight so
// the caller can produce accurate recovery events.
func (r *Registry) MarkDisconnected(id string) ([]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok || w.Status == Disconnected {
		return nil, false
	}
	leases := make([]string, 0, len(w.InFlight))
	for lease := range w.InFlight {
		leases = append(leases, lease)
	}
	w.Status = Disconnected
	w.ConnectionID = ""
	w.SlotsUsed = 0
	w.InFlight = make(map[string]string)
	w.DisconnectedAt = time.Now()
	return leases, true
}

func (r *Registry) SetStatus(id, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok {
		return errors.New("unknown worker")
	}
	switch status {
	case Connecting, Benchmarking, Ready, Paused, Disconnected:
	default:
		return errors.New("invalid worker status")
	}
	w.Status = status
	return nil
}

func (r *Registry) SetPause(id string, paused bool, policy string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok {
		return errors.New("unknown worker")
	}
	if paused {
		if policy != "finish" && policy != "cancel" {
			return errors.New("invalid pause policy")
		}
		w.Status = Paused
		w.PausePolicy = policy
	} else {
		if w.Status != Paused {
			return errors.New("worker is not paused")
		}
		w.Status = Ready
		w.PausePolicy = ""
	}
	return nil
}

func (r *Registry) SetCalibration(id string, durationMs, operations float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok {
		return errors.New("unknown worker")
	}
	w.CalibrationMs = durationMs
	if durationMs > 0 && operations > 0 {
		w.MeasuredOpsPerS = operations / (durationMs / 1000.0)
		if w.ThroughputEWMA <= 0 {
			w.ThroughputEWMA = w.MeasuredOpsPerS
		}
	}
	return nil
}

// UpdateCapabilities applies a refreshed capability report without changing
// identity or liveness. Kernels are validated before replacement.
func (r *Registry) UpdateCapabilities(id string, caps protocol.CapabilitiesPayload) error {
	if len(caps.Kernels) == 0 || len(caps.Kernels) > 16 {
		return errors.New("invalid kernel list")
	}
	if caps.MaxWorkers < 1 || caps.MaxWorkers > 16 {
		return errors.New("maxWorkers must be between 1 and 16")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok {
		return errors.New("unknown worker")
	}
	w.Capabilities = Capabilities{
		LogicalConcurrency: caps.LogicalConcurrency,
		Kernels:            append([]string(nil), caps.Kernels...),
		Wasm:               caps.Wasm,
		ResourceProfile:    caps.ResourceProfile,
		MaxWorkers:         caps.MaxWorkers,
	}
	return nil
}

func (r *Registry) SetRTT(id string, rtt float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.byID[id]; w != nil && rtt > 0 && rtt < 60000 {
		w.RTTMs = rtt
	}
}

func (r *Registry) Heartbeat(id string, payload protocol.HeartbeatPayload) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok {
		return errors.New("unknown worker")
	}
	w.LastHeartbeat = time.Now()
	if payload.Completed > w.CompletedTasks {
		w.CompletedTasks = payload.Completed
	}
	return nil
}

// AddInFlight / RemoveInFlight maintain slot accounting. The coordinator calls
// these while holding its own state lock, and the registry lock keeps API
// readers race-free.
func (r *Registry) AddInFlight(id, lease, taskID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok || w.Status != Ready {
		return errors.New("worker not ready")
	}
	if w.SlotsUsed >= w.SlotsTotal() {
		return errors.New("worker at capacity")
	}
	w.InFlight[lease] = taskID
	w.SlotsUsed++
	return nil
}

// InFlightLeases returns a detached list so callers can mutate slot state
// safely while iterating.
func (r *Registry) InFlightLeases(id string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	w, ok := r.byID[id]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(w.InFlight))
	for lease := range w.InFlight {
		out = append(out, lease)
	}
	return out
}

func (r *Registry) RemoveInFlight(id, lease string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.byID[id]
	if !ok {
		return "", false
	}
	taskID, exists := w.InFlight[lease]
	if !exists {
		return "", false
	}
	delete(w.InFlight, lease)
	if w.SlotsUsed > 0 {
		w.SlotsUsed--
	}
	return taskID, true
}

func (r *Registry) TimedOutWorkers(timeout time.Duration) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	out := make([]string, 0)
	for id, w := range r.byID {
		if w.Status != Disconnected && now.Sub(w.LastHeartbeat) > timeout {
			out = append(out, id)
		}
	}
	return out
}
