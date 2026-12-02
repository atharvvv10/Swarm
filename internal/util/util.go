// Package util holds small shared helpers. It intentionally has no internal
// dependencies so any package can import it without creating cycles.
package util

import (
	"crypto/rand"
	"encoding/hex"
	"hash/fnv"
	"time"
)

// RandomHex returns a cryptographically random identifier with n random bytes
// (2n hexadecimal characters).
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// A failure here means the OS CSPRNG is unavailable. There is no safe
		// fallback for session credentials, so fail loudly instead of weakening
		// the system.
		panic("util: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// RoomCode produces an unambiguous human-readable code. The alphabet omits
// 0/O/1/I to reduce transcription mistakes when inviting participants.
func RoomCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic("util: crypto/rand unavailable: " + err.Error())
	}
	out := make([]byte, len(b))
	for i, v := range b {
		out[i] = alphabet[int(v)%len(alphabet)]
	}
	return "SWARM-" + string(out)
}

// Checksum64 is an integrity checksum, not a proof of computational
// correctness. Verification documentation states this explicitly.
func Checksum64(b []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(b)
	return h.Sum64()
}

func UnixMilli(t time.Time) int64 { return t.UnixMilli() }

func Clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
