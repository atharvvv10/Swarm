package session

import (
	"testing"
	"time"
)

func TestRoleSeparationAndExpiry(t *testing.T) {
	m := NewManager(time.Hour)
	s := m.Create("test")
	if s.HostToken == s.ParticipantToken {
		t.Fatal("host and participant tokens must differ")
	}
	if _, err := m.AuthenticateHost(s.ID, s.ParticipantToken); err == nil {
		t.Fatal("participant token must not grant host access")
	}
	if _, err := m.AuthenticateParticipant(s.Code, s.HostToken); err == nil {
		t.Fatal("host token must not grant participant access")
	}
	if _, err := m.AuthenticateHost(s.ID, s.HostToken); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AuthenticateParticipant(s.Code, s.ParticipantToken); err != nil {
		t.Fatal(err)
	}
	if s.Public().HostToken != "" || s.Public().ParticipantToken != "" {
		t.Fatal("public session leaked credentials")
	}
}

func TestSweepRemovesExpiredSessions(t *testing.T) {
	m := NewManager(time.Millisecond)
	s := m.Create("short")
	time.Sleep(20 * time.Millisecond)
	ids := m.Sweep()
	if len(ids) != 1 || ids[0] != s.ID {
		t.Fatalf("unexpected sweep result: %v", ids)
	}
	if _, err := m.ByCode(s.Code); err == nil {
		t.Fatal("expired session still accessible")
	}
}
