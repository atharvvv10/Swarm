package coordinator

import (
	"testing"

	"github.com/swarm-project/swarm/internal/workloads"
)

func TestImageStoreIsSessionScoped(t *testing.T) {
	store := newImageStore()
	img := &workloads.ImageInput{Hash: "abc", Width: 4, Height: 4, Pixels: make([]byte, 64)}
	store.put("session-a", img)

	got, ok := store.get("session-a", "abc")
	if !ok || got != img {
		t.Fatal("expected the uploaded image to be returned for its own session")
	}
	if _, ok := store.get("session-b", "abc"); ok {
		t.Fatal("image leaked across sessions")
	}
	if _, ok := store.get("session-a", "def"); ok {
		t.Fatal("hash mismatch should not return an image")
	}

	store.drop("session-a")
	if _, ok := store.get("session-a", "abc"); ok {
		t.Fatal("dropped image is still available")
	}
}
