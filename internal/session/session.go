// Package session manages compute sessions, their role-separated credentials
// and expiry. All credential values are generated with crypto/rand.
package session

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/swarm-project/swarm/internal/util"
)

// Session is a host-owned compute session. A room code identifies it for
// humans; host and participant tokens grant distinct, non-interchangeable
// capabilities. Possessing a participant token never grants host operations.
type Session struct {
	ID               string    `json:"id"`
	Code             string    `json:"code"`
	Label            string    `json:"label"`
	HostToken        string    `json:"-"`
	ParticipantToken string    `json:"-"`
	CreatedAt        time.Time `json:"createdAt"`
	ExpiresAt        time.Time `json:"expiresAt"`
}

func (s *Session) Expired(now time.Time) bool { return !now.Before(s.ExpiresAt) }

// InviteKey is an independent lookup capability derived from the existing
// participant credential so it can be rebuilt when a session is restored.
func (s *Session) InviteKey() string {
	digest := sha256.Sum256([]byte("swarm invite v1:" + s.ParticipantToken))
	return strings.ToLower(base32.StdEncoding.EncodeToString(digest[:10]))
}

// Public returns a copy safe to serialise to clients. Credentials are omitted.
func (s *Session) Public() Session {
	copy := *s
	copy.HostToken = ""
	copy.ParticipantToken = ""
	return copy
}

// Manager is an in-memory session registry with expiry. Sessions are not
// durable; coordinator restart loses active sessions by design (MVP scope).
type Manager struct {
	mu       sync.RWMutex
	byID     map[string]*Session
	byCode   map[string]*Session
	byInvite map[string]*Session
	ttl      time.Duration
	now      func() time.Time
	onExpire func(*Session)
}

func NewManager(ttl time.Duration) *Manager {
	if ttl <= 0 {
		ttl = 4 * time.Hour
	}
	return &Manager{
		byID:     make(map[string]*Session),
		byCode:   make(map[string]*Session),
		byInvite: make(map[string]*Session),
		ttl:      ttl,
		now:      time.Now,
	}
}

// SetExpiryHook registers a callback invoked exactly once when a session is
// swept. Used by the coordinator to emit session.expired events.
func (m *Manager) SetExpiryHook(fn func(*Session)) {
	m.mu.Lock()
	m.onExpire = fn
	m.mu.Unlock()
}

func (m *Manager) Create(label string) *Session {
	now := m.now()
	for {
		s := &Session{
			ID:               util.RandomHex(12),
			Code:             util.RoomCode(),
			Label:            label,
			HostToken:        util.RandomHex(24),
			ParticipantToken: util.RandomHex(24),
			CreatedAt:        now,
			ExpiresAt:        now.Add(m.ttl),
		}
		m.mu.Lock()
		key := s.InviteKey()
		if m.byCode[s.Code] == nil && m.byInvite[key] == nil {
			m.byID[s.ID] = s
			m.byCode[s.Code] = s
			m.byInvite[key] = s
			m.mu.Unlock()
			return s
		}
		m.mu.Unlock()
	}
}

func (m *Manager) ByInviteKey(key string) (*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.byInvite[strings.ToLower(key)]
	if s == nil || s.Expired(m.now()) {
		return nil, errors.New("unknown or expired invite")
	}
	return s, nil
}

func (m *Manager) ByID(id string) (*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.byID[id]
	if !ok {
		return nil, errors.New("unknown session")
	}
	if s.Expired(m.now()) {
		return nil, errors.New("session expired")
	}
	return s, nil
}

func (m *Manager) ByCode(code string) (*Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.byCode[code]
	if !ok {
		return nil, errors.New("unknown session code")
	}
	if s.Expired(m.now()) {
		return nil, errors.New("session expired")
	}
	return s, nil
}

// ValidHostToken reports whether token grants host operations for this session.
func (s *Session) ValidHostToken(token string) bool { return sameToken(token, s.HostToken) }

// ValidParticipantToken reports whether token grants participation.
func (s *Session) ValidParticipantToken(token string) bool {
	return sameToken(token, s.ParticipantToken)
}

// sameToken avoids leaking token content through comparison timing. Tokens are
// fixed-length hex strings, so a mismatch in length is already public metadata.
func sameToken(got, want string) bool {
	if len(got) != len(want) || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// AuthenticateHost verifies the host credential without logging it.
func (m *Manager) AuthenticateHost(sessionID, token string) (*Session, error) {
	s, err := m.ByID(sessionID)
	if err != nil {
		return nil, err
	}
	if !s.ValidHostToken(token) {
		return nil, errors.New("invalid host credential")
	}
	return s, nil
}

func (m *Manager) AuthenticateParticipant(code, token string) (*Session, error) {
	s, err := m.ByCode(code)
	if err != nil {
		return nil, err
	}
	if !s.ValidParticipantToken(token) {
		return nil, errors.New("invalid participant credential")
	}
	return s, nil
}

// Sweep removes expired sessions and returns their IDs.
func (m *Manager) Sweep() []string {
	m.mu.Lock()
	now := m.now()
	expired := make([]*Session, 0)
	for id, s := range m.byID {
		if s.Expired(now) {
			expired = append(expired, s)
			delete(m.byID, id)
			delete(m.byCode, s.Code)
			delete(m.byInvite, s.InviteKey())
		}
	}
	hook := m.onExpire
	m.mu.Unlock()
	ids := make([]string, 0, len(expired))
	for _, s := range expired {
		ids = append(ids, s.ID)
		if hook != nil {
			hook(s)
		}
	}
	return ids
}

// Export detaches every session, including credentials, for durable storage.
// Callers must write the result to a file with owner-only permissions.
func (m *Manager) Export() []Session {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Session, 0, len(m.byID))
	for _, s := range m.byID {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Restore replaces all sessions with a durable snapshot. It is intended for
// coordinator startup only, before any clients connect.
func (m *Manager) Restore(items []Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	byID := make(map[string]*Session, len(items))
	byCode := make(map[string]*Session, len(items))
	byInvite := make(map[string]*Session, len(items))
	for i := range items {
		s := items[i]
		if s.ID == "" || s.Code == "" || s.HostToken == "" || s.ParticipantToken == "" {
			return errors.New("restored session is missing id, code or credentials")
		}
		if _, exists := byID[s.ID]; exists {
			return errors.New("duplicate restored session id")
		}
		if _, exists := byCode[s.Code]; exists {
			return errors.New("duplicate restored session code")
		}
		copy := s
		key := s.InviteKey()
		if byInvite[key] != nil {
			return errors.New("duplicate restored invite key")
		}
		byID[copy.ID] = &copy
		byCode[copy.Code] = &copy
		byInvite[key] = &copy
	}
	m.byID = byID
	m.byCode = byCode
	m.byInvite = byInvite
	return nil
}
