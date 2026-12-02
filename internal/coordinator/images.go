package coordinator

import (
	"errors"
	"sync"

	"github.com/swarm-project/swarm/internal/workloads"
)

// imageStore keeps at most one host-supplied source image per session. Uploads
// are memory-only, matching the project's session-lifetime model: they are
// dropped when the session expires or the process exits. Completed job specs
// embed their tiles, so verification never depends on this store.
type imageStore struct {
	mu        sync.Mutex
	bySession map[string]*workloads.ImageInput
}

func newImageStore() *imageStore {
	return &imageStore{bySession: make(map[string]*workloads.ImageInput)}
}

func (s *imageStore) put(sessionID string, img *workloads.ImageInput) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bySession[sessionID] = img
}

func (s *imageStore) get(sessionID, hash string) (*workloads.ImageInput, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	img, ok := s.bySession[sessionID]
	if !ok || img.Hash != hash {
		return nil, false
	}
	return img, true
}

func (s *imageStore) drop(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.bySession, sessionID)
}

// StoreImage validates the session and replaces its current source image. State
// snapshots persist tasks and specs, so uploads are refused while persistence is
// enabled rather than writing source pixels or tile fragments to disk.
func (c *Coordinator) StoreImage(sessionID string, img *workloads.ImageInput) error {
	if c.cfg.StateDir != "" {
		return errors.New("image upload is unavailable while state persistence is enabled")
	}
	if _, err := c.sessions.ByID(sessionID); err != nil {
		return err
	}
	c.images.put(sessionID, img)
	return nil
}

// Image returns the session's current upload when its hash matches.
func (c *Coordinator) Image(sessionID, hash string) (*workloads.ImageInput, bool) {
	return c.images.get(sessionID, hash)
}
