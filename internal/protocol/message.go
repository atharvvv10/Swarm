// Package protocol defines the versioned wire format shared by the Go
// coordinator and the browser runtime. Every message is a JSON envelope with a
// typed payload. The payload is decoded only after the envelope has been
// validated, which keeps malformed input from reaching coordinator state.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Version is the current protocol version. Peers advertising a different major
// version are rejected during HELLO.
const Version = 1

// Message type names. These are intentionally stable strings: they are part of
// the public wire contract documented in PROTOCOL.md.
const (
	Hello           = "HELLO"
	JoinAccepted    = "JOIN_ACCEPTED"
	JoinRejected    = "JOIN_REJECTED"
	WorkerRegister  = "WORKER_REGISTER"
	Capabilities    = "CAPABILITIES"
	BenchmarkResult = "BENCHMARK_RESULT"
	WorkerReady     = "WORKER_READY"
	WorkerPause     = "WORKER_PAUSE"
	WorkerResume    = "WORKER_RESUME"
	Heartbeat       = "HEARTBEAT"
	RequestTask     = "REQUEST_TASK"
	TaskAssign      = "TASK_ASSIGN"
	TaskStarted     = "TASK_STARTED"
	TaskProgress    = "TASK_PROGRESS"
	TaskResult      = "TASK_RESULT"
	TaskFailed      = "TASK_FAILED"
	TaskCancel      = "TASK_CANCEL"
	TaskAck         = "TASK_ACK"
	JobSubmit       = "JOB_SUBMIT"
	JobCancel       = "JOB_CANCEL"
	SessionState    = "SESSION_STATE"
	ClusterEvent    = "CLUSTER_EVENT"
	Error           = "ERROR"
	Ping            = "PING"
	Pong            = "PONG"
)

var allowedTypes = map[string]struct{}{
	Hello: {}, JoinAccepted: {}, JoinRejected: {}, WorkerRegister: {},
	Capabilities: {}, BenchmarkResult: {}, WorkerReady: {}, WorkerPause: {},
	WorkerResume: {}, Heartbeat: {}, RequestTask: {}, TaskAssign: {},
	TaskStarted: {}, TaskProgress: {}, TaskResult: {}, TaskFailed: {},
	TaskCancel: {}, TaskAck: {}, JobSubmit: {}, JobCancel: {},
	SessionState: {}, ClusterEvent: {}, Error: {}, Ping: {}, Pong: {},
}

// Message is the common envelope. Payload is deliberately raw so that we can
// validate the envelope before decoding a type-specific payload.
type Message struct {
	V       int             `json:"v"`
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Session string          `json:"session,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Decode validates an envelope and its declared type before any payload is
// interpreted by a consumer.
func Decode(data []byte, maxPayload int) (*Message, error) {
	if len(data) == 0 {
		return nil, errors.New("empty message")
	}
	if len(data) > maxPayload {
		return nil, fmt.Errorf("message exceeds %d byte limit", maxPayload)
	}
	var m Message
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("invalid JSON envelope: %w", err)
	}
	if m.V != Version {
		return nil, fmt.Errorf("unsupported protocol version %d (expected %d)", m.V, Version)
	}
	if _, ok := allowedTypes[m.Type]; !ok {
		return nil, fmt.Errorf("unknown message type %q", m.Type)
	}
	if len(m.ID) > 128 {
		return nil, errors.New("correlation id too long")
	}
	if len(m.Session) > 128 {
		return nil, errors.New("session id too long")
	}
	if len(m.Payload) > maxPayload {
		return nil, errors.New("payload too large")
	}
	return &m, nil
}

// PayloadInto decodes the raw payload into a caller-provided struct. Unknown
// fields are rejected so protocol drift cannot silently reach state mutation.
func (m *Message) PayloadInto(dst any) error {
	if len(m.Payload) == 0 {
		return errors.New("missing payload")
	}
	dec := json.NewDecoder(bytes.NewReader(m.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid %s payload: %w", m.Type, err)
	}
	return nil
}

// MustPayload marshals a payload for outbound messages. Callers on the server
// always construct valid payload structs, so an error here would be a bug.
func MustPayload(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("protocol: cannot marshal payload: %v", err))
	}
	return b
}

// New is a convenience constructor for server-originated messages.
func New(typ, id, session string, payload any) Message {
	return Message{
		V:       Version,
		Type:    typ,
		ID:      id,
		Session: session,
		Payload: MustPayload(payload),
	}
}

// --- Payload types ---------------------------------------------------------

type HelloPayload struct {
	Role      string `json:"role"`
	SessionID string `json:"sessionId,omitempty"`
	Code      string `json:"code,omitempty"`
	Token     string `json:"token"`
	Label     string `json:"label,omitempty"`
	Client    string `json:"client,omitempty"`
}

type JoinAcceptedPayload struct {
	SessionID        string `json:"sessionId"`
	Role             string `json:"role"`
	WorkerID         string `json:"workerId,omitempty"`
	WorkerCredential string `json:"workerCredential,omitempty"`
	ServerTime       int64  `json:"serverTime"`
}

type JoinRejectedPayload struct {
	Reason string `json:"reason"`
}

type WorkerRegisterPayload struct {
	Label        string              `json:"label"`
	Credential   string              `json:"credential"`
	InstanceID   string              `json:"instanceId"`
	Capabilities CapabilitiesPayload `json:"capabilities"`
}

type CapabilitiesPayload struct {
	LogicalConcurrency int      `json:"logicalConcurrency"`
	Kernels            []string `json:"kernels"`
	Wasm               bool     `json:"wasm"`
	ResourceProfile    string   `json:"resourceProfile"`
	MaxWorkers         int      `json:"maxWorkers"`
}

type BenchmarkResultPayload struct {
	Kernel     string  `json:"kernel"`
	DurationMs float64 `json:"durationMs"`
	Operations int64   `json:"operations"`
	Throughput float64 `json:"throughput"`
}

type WorkerReadyPayload struct {
	Ready bool `json:"ready"`
}

type WorkerPausePayload struct {
	Paused bool   `json:"paused"`
	Policy string `json:"policy"` // "finish" or "cancel"
}

type HeartbeatPayload struct {
	Timestamp  int64   `json:"timestamp"`
	RttMs      float64 `json:"rttMs"`
	InFlight   int     `json:"inFlight"`
	Completed  int64   `json:"completed"`
	QueueDepth int     `json:"queueDepth"`
}

type PongPayload struct {
	Echo      int64  `json:"echo"`
	ServerAt  int64  `json:"serverAt"`
	ActiveJob string `json:"activeJob,omitempty"`
}

type RequestTaskPayload struct {
	WorkerID  string `json:"workerId"`
	Capacity  int    `json:"capacity"`
	Completed int64  `json:"completed"`
}

type TaskAssignPayload struct {
	TaskID     string          `json:"taskId"`
	JobID      string          `json:"jobId"`
	LeaseID    string          `json:"leaseId"`
	WorkloadID string          `json:"workloadId"`
	Version    string          `json:"version"`
	Kind       string          `json:"kind"`
	Attempt    int             `json:"attempt"`
	Params     json.RawMessage `json:"params"`
	ExpiresAt  int64           `json:"expiresAt"`
	LeaseMs    int             `json:"leaseMs"`
}

type TaskStartedPayload struct {
	TaskID  string `json:"taskId"`
	JobID   string `json:"jobId"`
	LeaseID string `json:"leaseId"`
}

type TaskProgressPayload struct {
	TaskID   string  `json:"taskId"`
	JobID    string  `json:"jobId"`
	LeaseID  string  `json:"leaseId"`
	Progress float64 `json:"progress"`
}

type TaskResultPayload struct {
	TaskID    string  `json:"taskId"`
	JobID     string  `json:"jobId"`
	LeaseID   string  `json:"leaseId"`
	Data      string  `json:"data"`     // base64 of raw bytes
	Checksum  string  `json:"checksum"` // decimal uint64; JS BigInt safe
	ComputeMs float64 `json:"computeMs"`
	Bytes     int     `json:"bytes"`
}

type TaskFailedPayload struct {
	TaskID  string `json:"taskId"`
	LeaseID string `json:"leaseId"`
	Reason  string `json:"reason"`
}

type TaskCancelPayload struct {
	TaskID  string `json:"taskId"`
	LeaseID string `json:"leaseId"`
	Reason  string `json:"reason"`
}

type TaskAckPayload struct {
	TaskID   string `json:"taskId"`
	LeaseID  string `json:"leaseId"`
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"`
}

type JobSubmitPayload struct {
	WorkloadID   string          `json:"workloadId"`
	Config       json.RawMessage `json:"config"`
	Scheduler    string          `json:"scheduler"`
	Mode         string          `json:"mode"` // "distributed" or "single"
	Verification string          `json:"verification,omitempty"`
	Label        string          `json:"label,omitempty"`
}

type JobCancelPayload struct {
	JobID string `json:"jobId"`
}

type SessionStatePayload struct {
	Session  any   `json:"session"`
	Workers  []any `json:"workers"`
	Jobs     []any `json:"jobs"`
	Events   []any `json:"events"`
	ServerAt int64 `json:"serverAt"`
}

type ClusterEventPayload struct {
	Event any `json:"event"`
}

type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
