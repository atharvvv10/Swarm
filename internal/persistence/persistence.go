// Package persistence writes atomic, owner-only snapshots of coordinator state.
// Snapshots are a restart aid, not a distributed log: in-flight jobs are marked
// failed when a snapshot is restored because their sockets and leases are gone.
package persistence

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/metrics"
	"github.com/swarm-project/swarm/internal/session"
	"github.com/swarm-project/swarm/internal/tasks"
	"github.com/swarm-project/swarm/internal/workloads"
)

const (
	SnapshotVersion = 1
	StateFileName   = "state.json"
	maxSnapshot     = 256 << 20
)

// PersistedSession adds the private fields that session.Session deliberately
// hides from REST responses. The state file must be protected like any other
// credential store.
type PersistedSession struct {
	session.Session
	HostToken        string `json:"hostToken"`
	ParticipantToken string `json:"participantToken"`
}

// PersistedJob adds the private fields that jobs.Job deliberately hides from
// REST responses. Accepted result bytes are base64-encoded by encoding/json.
type PersistedJob struct {
	jobs.Job
	Specs          []workloads.TaskSpec       `json:"specs"`
	Results        map[string][]byte          `json:"results"`
	ResultMetadata map[string]json.RawMessage `json:"resultMetadata"`
}

type Snapshot struct {
	Version  int                  `json:"version"`
	SavedAt  time.Time            `json:"savedAt"`
	Sequence uint64               `json:"sequence"`
	Sessions []PersistedSession   `json:"sessions"`
	Jobs     []PersistedJob       `json:"jobs"`
	Tasks    []*tasks.Task        `json:"tasks"`
	Events   []events.Event       `json:"events"`
	Metrics  []metrics.JobMetrics `json:"metrics"`
}

func StatePath(dir string) string { return filepath.Join(dir, StateFileName) }

func Save(path string, snap Snapshot) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// Windows cannot always replace an existing destination in one call.
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return fmt.Errorf("replace state file: %w", err)
		}
		if retryErr := os.Rename(tmpName, path); retryErr != nil {
			return fmt.Errorf("replace state file: %w", retryErr)
		}
	}
	ok = true
	return nil
}

func Load(path string) (Snapshot, error) {
	var snap Snapshot
	f, err := os.Open(path)
	if err != nil {
		return snap, err
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, maxSnapshot))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&snap); err != nil {
		return snap, fmt.Errorf("decode state snapshot: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return snap, errors.New("state snapshot contains trailing data")
	}
	if snap.Version != SnapshotVersion {
		return snap, fmt.Errorf("unsupported state snapshot version %d", snap.Version)
	}
	return snap, nil
}
