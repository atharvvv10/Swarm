// Package events implements the coordinator's append-only event stream.
// Events are the single source of truth for the UI's live event log and for
// post-hoc benchmark reports.
package events

import (
	"encoding/json"
	"sort"
	"sync"
	"time"
)

// Event is a factual, timestamped coordinator observation. Payload contains
// only metadata; large result payloads are stored with the task instead.
type Event struct {
	Seq       uint64          `json:"seq"`
	Type      string          `json:"type"`
	SessionID string          `json:"sessionId,omitempty"`
	JobID     string          `json:"jobId,omitempty"`
	TaskID    string          `json:"taskId,omitempty"`
	WorkerID  string          `json:"workerId,omitempty"`
	Timestamp int64           `json:"timestamp"`
	Message   string          `json:"message"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// Event type constants.
const (
	CoordinatorRestored = "coordinator.restored"
	SessionCreated      = "session.created"
	SessionExpired      = "session.expired"
	WorkerJoined        = "worker.joined"
	WorkerCapabilities  = "worker.capabilities"
	WorkerCalibrated    = "worker.calibrated"
	WorkerReady         = "worker.ready"
	WorkerDisconnected  = "worker.disconnected"
	WorkerReconnected   = "worker.reconnected"
	WorkerPaused        = "worker.paused"
	WorkerResumed       = "worker.resumed"
	JobSubmitted        = "job.submitted"
	JobRunning          = "job.running"
	JobWaitingWorkers   = "job.waiting_for_workers"
	JobCompleted        = "job.completed"
	JobFailed           = "job.failed"
	JobCancelled        = "job.cancelled"
	TaskQueued          = "task.queued"
	TaskAssigned        = "task.assigned"
	TaskStarted         = "task.started"
	TaskProgress        = "task.progress"
	TaskCompleted       = "task.completed"
	TaskFailed          = "task.failed"
	TaskLeaseExpired    = "task.lease_expired"
	TaskReassigned      = "task.reassigned"
	TaskCancelled       = "task.cancelled"
	ResultRejected      = "result.rejected"
	JobVerification     = "job.verification"
)

// Bus keeps a bounded in-memory ring of events and supports subscriptions.
// Subscribers that cannot keep up are disconnected rather than blocking
// coordinator state transitions.
type Bus struct {
	mu       sync.RWMutex
	next     uint64
	ring     []Event
	capacity int
	subs     map[uint64]chan Event
	nextSub  uint64
}

func NewBus(capacity int) *Bus {
	if capacity < 16 {
		capacity = 16
	}
	return &Bus{
		ring:     make([]Event, 0, capacity),
		capacity: capacity,
		subs:     make(map[uint64]chan Event),
	}
}

// Publish appends an event and fans it out to subscribers without blocking.
func (b *Bus) Publish(e Event) Event {
	b.mu.Lock()
	b.next++
	e.Seq = b.next
	if e.Timestamp == 0 {
		e.Timestamp = time.Now().UnixMilli()
	}
	b.ring = append(b.ring, e)
	if len(b.ring) > b.capacity {
		copy(b.ring, b.ring[len(b.ring)-b.capacity:])
		b.ring = b.ring[:b.capacity]
	}
	subs := make([]chan Event, 0, len(b.subs))
	for _, ch := range b.subs {
		subs = append(subs, ch)
	}
	b.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- e:
		default:
			// Slow subscriber: drop the event. The UI can resynchronise from
			// the authoritative snapshot endpoint using the last seen sequence.
		}
	}
	return e
}

// Subscribe registers a buffered channel. The caller must eventually call
// Unsubscribe to avoid leaking channels.
func (b *Bus) Subscribe(buffer int) (uint64, <-chan Event) {
	if buffer < 1 {
		buffer = 1
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextSub++
	ch := make(chan Event, buffer)
	b.subs[b.nextSub] = ch
	return b.nextSub, ch
}

func (b *Bus) Unsubscribe(id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.subs[id]; ok {
		delete(b.subs, id)
		close(ch)
	}
}

// Since returns events with sequence greater than seq, up to limit.
func (b *Bus) Since(seq uint64, limit int) []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit <= 0 || limit > b.capacity {
		limit = b.capacity
	}
	out := make([]Event, 0, limit)
	for i := len(b.ring) - 1; i >= 0 && len(out) < limit; i-- {
		if b.ring[i].Seq > seq {
			out = append(out, b.ring[i])
		}
	}
	// Reverse into ascending order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func (b *Bus) Latest(limit int) []Event { return b.Since(0, limit) }

// NextSeq returns the next sequence number that Publish will assign.
func (b *Bus) NextSeq() uint64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.next + 1
}

// All returns every retained event in ascending sequence order.
func (b *Bus) All() []Event {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Event, len(b.ring))
	copy(out, b.ring)
	return out
}

// Restore replaces the bounded ring with durable events and resumes sequence
// numbering above every restored event. nextSeq is the value NextSeq reported
// when the snapshot was taken. Caller holds the coordinator lock.
func (b *Bus) Restore(items []Event, nextSeq uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	ring := append([]Event(nil), items...)
	sort.Slice(ring, func(i, j int) bool { return ring[i].Seq < ring[j].Seq })
	last := uint64(0)
	if nextSeq > 0 {
		last = nextSeq - 1
	}
	for _, e := range ring {
		if e.Seq > last {
			last = e.Seq
		}
	}
	if len(ring) > b.capacity {
		ring = append([]Event(nil), ring[len(ring)-b.capacity:]...)
	}
	b.ring = ring
	b.next = last
	return nil
}
