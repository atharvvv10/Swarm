package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/swarm-project/swarm/internal/api"
	"github.com/swarm-project/swarm/internal/coordinator"
)

func TestTLSConfigIsReportedAndAppliedToInvites(t *testing.T) {
	cfg := coordinator.DefaultConfig()
	cfg.StaticDir = t.TempDir()
	c := coordinator.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	c.Start(ctx)
	srv := httptest.NewServer(api.NewServer(api.Config{
		Coordinator: c, StaticDir: cfg.StaticDir, Addr: "127.0.0.1:8443",
		Version: "test", TLS: true, State: true,
	}).Handler())
	t.Cleanup(func() {
		srv.Close()
		c.Stop()
		cancel()
	})

	res, err := srv.Client().Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if got := res.Header.Get("Strict-Transport-Security"); !strings.Contains(got, "max-age=") {
		t.Fatalf("HSTS header = %q", got)
	}
	var config struct {
		TLS              bool `json:"tls"`
		StatePersistence bool `json:"statePersistence"`
	}
	if err := json.NewDecoder(res.Body).Decode(&config); err != nil {
		t.Fatal(err)
	}
	if !config.TLS || !config.StatePersistence {
		t.Fatalf("config flags = %+v", config)
	}

	created := request(t, srv.Client(), http.MethodPost, srv.URL+"/api/sessions", map[string]any{"label": "tls"}, nil)
	defer created.Body.Close()
	var body struct {
		InviteURL string `json:"inviteURL"`
	}
	if err := json.NewDecoder(created.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body.InviteURL, "https://127.0.0.1:8443/join?") {
		t.Fatalf("invite URL = %q", body.InviteURL)
	}
}

func TestEventLimitQueryIsHonoured(t *testing.T) {
	srv, _ := newTestServer(t)
	created := request(t, srv.Client(), http.MethodPost, srv.URL+"/api/sessions", map[string]any{"label": "events"}, nil)
	defer created.Body.Close()
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create session status = %d", created.StatusCode)
	}
	var sess struct {
		Code      string `json:"code"`
		HostToken string `json:"hostToken"`
	}
	if err := json.NewDecoder(created.Body).Decode(&sess); err != nil {
		t.Fatal(err)
	}

	res := request(t, srv.Client(), http.MethodGet, srv.URL+"/api/events?session="+sess.Code+"&limit=1", nil, map[string]string{
		"X-Swarm-Host-Token": sess.HostToken,
	})
	defer res.Body.Close()
	var events []json.RawMessage
	if err := json.NewDecoder(res.Body).Decode(&events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events with limit=1 = %d, want 1", len(events))
	}

	invalid := request(t, srv.Client(), http.MethodGet, srv.URL+"/api/events?session="+sess.Code+"&limit=0", nil, map[string]string{
		"X-Swarm-Host-Token": sess.HostToken,
	})
	defer invalid.Body.Close()
	if invalid.StatusCode != http.StatusBadRequest {
		t.Fatalf("limit=0 status = %d, want 400", invalid.StatusCode)
	}
}
