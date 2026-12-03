// Package transport owns WebSocket connections, framing limits, rate limits
// and bounded outbound queues. It contains no distributed-system semantics:
// validated messages are handed to the coordinator through callbacks.
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/util"
)

type Config struct {
	MaxClients   int
	ReadLimit    int64
	QueueSize    int
	RatePerSec   int
	WriteTimeout time.Duration
}

func DefaultConfig() Config {
	return Config{
		MaxClients: 128, ReadLimit: 4 << 20, QueueSize: 64,
		RatePerSec: 120, WriteTimeout: 5 * time.Second,
	}
}

// Client is one authenticated-or-pending WebSocket peer. Role and identity are
// mutated only by the coordinator's single message-handling goroutine path;
// atomic-style accessors keep readers race-free.
type Client struct {
	ID        string
	Conn      *websocket.Conn
	Role      string
	SessionID string
	WorkerID  string

	hub  *Hub
	out  chan []byte
	done chan struct{}
	once sync.Once

	mu         sync.Mutex
	tokens     float64
	lastRefill time.Time
	received   uint64
	sent       uint64
}

// NewClient constructs a client with initialised queues. Production sockets use
// it directly; tests use it when a handler may enqueue a rejection or ack.
func NewClient(id string, queueSize int) *Client {
	if queueSize < 4 {
		queueSize = 64
	}
	return &Client{
		ID: id, out: make(chan []byte, queueSize), done: make(chan struct{}),
		lastRefill: time.Now(),
	}
}

func (c *Client) Enqueue(m protocol.Message) bool {
	b, err := json.Marshal(m)
	if err != nil {
		return false
	}
	select {
	case c.out <- b:
		return true
	default:
		// Slow consumer: drop the connection rather than blocking coordinator
		// state transitions on a stalled TCP socket.
		if c.hub != nil {
			role, sessionID, workerID := c.Identity()
			c.hub.log.Warn("websocket queue full", "client", c.ID, "role", role,
				"session", sessionID, "worker", workerID, "messageType", m.Type, "frameBytes", len(b))
		}
		c.closeNow()
		return false
	}
}

func (c *Client) EnqueueEvent(event any) bool {
	_, sid, _ := c.Identity()
	return c.Enqueue(protocol.New(protocol.ClusterEvent, util.RandomHex(8), sid,
		protocol.ClusterEventPayload{Event: event}))
}

func (c *Client) Close() {
	c.once.Do(func() {
		close(c.done)
		c.Conn.Close(websocket.StatusNormalClosure, "closed")
	})
}

func (c *Client) closeNow() {
	c.once.Do(func() {
		close(c.done)
		if c.Conn != nil {
			_ = c.Conn.CloseNow()
		}
	})
}

// Identity accessors keep role/session/worker fields race-free against the
// hub's lookup goroutines.
func (c *Client) Identity() (role, sessionID, workerID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Role, c.SessionID, c.WorkerID
}

func (c *Client) SetIdentity(role, sessionID string) {
	c.mu.Lock()
	c.Role = role
	c.SessionID = sessionID
	c.mu.Unlock()
}

func (c *Client) SetWorkerID(id string) {
	c.mu.Lock()
	c.WorkerID = id
	c.mu.Unlock()
}

func (c *Client) Stats() (uint64, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.received, c.sent
}

// acquire applies per-client rate limiting as backpressure. A protocol message
// is never silently discarded: if the bucket is empty, the single reader waits
// for a token before decoding the next frame. This preserves message order and
// prevents a burst of small tasks from stranding leases whose RESULT or
// REQUEST_TASK frame happened to arrive in the same wall-clock second.
func (c *Client) acquire(cfg Config) {
	for {
		c.mu.Lock()
		now := time.Now()
		if c.lastRefill.IsZero() {
			c.lastRefill = now
		}
		capacity := float64(cfg.RatePerSec)
		c.tokens += now.Sub(c.lastRefill).Seconds() * capacity
		if c.tokens > capacity {
			c.tokens = capacity
		}
		c.lastRefill = now
		if c.tokens >= 1 {
			c.tokens--
			c.received++
			c.mu.Unlock()
			return
		}
		delay := time.Duration((1 - c.tokens) / capacity * float64(time.Second))
		c.mu.Unlock()
		if delay < time.Millisecond {
			delay = time.Millisecond
		}
		time.Sleep(delay)
	}
}

type Hub struct {
	cfg       Config
	log       *slog.Logger
	mu        sync.RWMutex
	clients   map[string]*Client
	onMessage func(*Client, *protocol.Message)
	onClose   func(*Client)
}

func NewHub(cfg Config, log *slog.Logger, onMessage func(*Client, *protocol.Message), onClose func(*Client)) *Hub {
	if cfg.MaxClients < 1 {
		cfg.MaxClients = 128
	}
	if cfg.ReadLimit < 1024 {
		cfg.ReadLimit = 4 << 20
	}
	if cfg.QueueSize < 4 {
		cfg.QueueSize = 64
	}
	if cfg.RatePerSec < 4 {
		cfg.RatePerSec = 120
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 5 * time.Second
	}
	return &Hub{
		cfg: cfg, log: log, clients: make(map[string]*Client),
		onMessage: onMessage, onClose: onClose,
	}
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	count := len(h.clients)
	h.mu.RUnlock()
	if count >= h.cfg.MaxClients {
		http.Error(w, "connection limit reached", http.StatusServiceUnavailable)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{"swarm.v1"},
	})
	if err != nil {
		h.log.Warn("websocket accept failed", "error", err)
		return
	}
	conn.SetReadLimit(h.cfg.ReadLimit)

	c := NewClient(util.RandomHex(8), h.cfg.QueueSize)
	c.Conn = conn
	c.hub = h
	c.tokens = float64(h.cfg.RatePerSec)
	h.mu.Lock()
	h.clients[c.ID] = c
	h.mu.Unlock()

	go h.writer(c)
	h.reader(c)
}

func (h *Hub) writer(c *Client) {
	for {
		select {
		case <-c.done:
			return
		case b := <-c.out:
			ctx, cancel := context.WithTimeout(context.Background(), h.cfg.WriteTimeout)
			err := c.Conn.Write(ctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				role, sessionID, workerID := c.Identity()
				h.log.Warn("websocket write ended", "client", c.ID, "role", role,
					"session", sessionID, "worker", workerID, "frameBytes", len(b), "error", err)
				c.closeNow()
				return
			}
			c.mu.Lock()
			c.sent++
			c.mu.Unlock()
		}
	}
}

func (h *Hub) reader(c *Client) {
	defer func() {
		c.Close()
		h.mu.Lock()
		delete(h.clients, c.ID)
		h.mu.Unlock()
		if h.onClose != nil {
			h.onClose(c)
		}
	}()

	for {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		typ, data, err := c.Conn.Read(ctx)
		cancel()
		if err != nil {
			if !errors.Is(err, context.Canceled) && websocket.CloseStatus(err) != websocket.StatusNormalClosure {
				h.log.Debug("websocket read ended", "client", c.ID, "error", err)
			}
			return
		}
		if typ != websocket.MessageText {
			h.sendError(c, "BINARY_NOT_ALLOWED", "text frames required for control messages")
			continue
		}
		c.acquire(h.cfg)
		msg, err := protocol.Decode(data, int(h.cfg.ReadLimit))
		if err != nil {
			h.sendError(c, "INVALID_MESSAGE", err.Error())
			continue
		}
		h.onMessage(c, msg)
	}
}

func (h *Hub) sendError(c *Client, code, message string) {
	_, sid, _ := c.Identity()
	c.Enqueue(protocol.New(protocol.Error, util.RandomHex(8), sid,
		protocol.ErrorPayload{Code: code, Message: message}))
}

// BroadcastHosts sends dashboard data only to authenticated host sockets.
// Build the message lazily because worker-only sessions do not use it.
func (h *Hub) BroadcastHosts(sessionID string, build func() protocol.Message) {
	h.mu.RLock()
	targets := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		role, sid, _ := c.Identity()
		if role == "host" && sid == sessionID {
			targets = append(targets, c)
		}
	}
	h.mu.RUnlock()
	if len(targets) == 0 {
		return
	}
	m := build()
	for _, c := range targets {
		c.Enqueue(m)
	}
}

func (h *Hub) BroadcastEvent(sessionID string, event any) {
	h.BroadcastHosts(sessionID, func() protocol.Message {
		return protocol.New(protocol.ClusterEvent, util.RandomHex(8), sessionID,
			protocol.ClusterEventPayload{Event: event})
	})
}

// ByConnectionID resolves the socket that owns a coordinator-issued connection
// ID. Callers that need the current worker socket must obtain that ID from the
// worker registry instead of searching by mutable worker identity.
func (h *Hub) ByConnectionID(connectionID string) *Client {
	if connectionID == "" {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.clients[connectionID]
}

func (h *Hub) CloseAll() {
	h.mu.RLock()
	targets := make([]*Client, 0, len(h.clients))
	for _, c := range h.clients {
		targets = append(targets, c)
	}
	h.mu.RUnlock()
	for _, c := range targets {
		c.Close()
	}
}
