package persistence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/session"
)

func TestSaveAndLoadSnapshot(t *testing.T) {
	path := StatePath(t.TempDir())
	want := Snapshot{
		Version:  SnapshotVersion,
		Sequence: 3,
		Sessions: []PersistedSession{{
			Session:   session.Session{ID: "s1", Code: "CODE", Label: "test"},
			HostToken: "host-token", ParticipantToken: "participant-token",
		}},
		Events: []events.Event{{Seq: 1, Type: events.SessionCreated, Message: "created"}},
	}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != want.Version || got.Sequence != want.Sequence {
		t.Fatalf("version/sequence = %d/%d, want %d/%d", got.Version, got.Sequence, want.Version, want.Sequence)
	}
	if len(got.Sessions) != 1 || got.Sessions[0].HostToken != "host-token" {
		t.Fatalf("restored sessions = %+v", got.Sessions)
	}
	if len(got.Events) != 1 || got.Events[0].Type != events.SessionCreated {
		t.Fatalf("restored events = %+v", got.Events)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".state-") {
			t.Fatalf("temporary state file was not removed: %s", entry.Name())
		}
	}
}

func TestLoadRejectsUnsupportedVersionAndTrailingData(t *testing.T) {
	dir := t.TempDir()
	badVersion := filepath.Join(dir, "version.json")
	if err := os.WriteFile(badVersion, []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(badVersion); err == nil || !strings.Contains(err.Error(), "unsupported state snapshot version") {
		t.Fatalf("version error = %v", err)
	}

	trailing := filepath.Join(dir, "trailing.json")
	body := `{"version":1}` + "\n" + `{"version":1}`
	if err := os.WriteFile(trailing, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(trailing); err == nil || !strings.Contains(err.Error(), "trailing data") {
		t.Fatalf("trailing data error = %v", err)
	}
}
