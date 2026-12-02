package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/swarm-project/swarm/internal/api"
	"github.com/swarm-project/swarm/internal/coordinator"
)

func newAuthTestServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	cfg := coordinator.DefaultConfig()
	cfg.StaticDir = t.TempDir()
	c := coordinator.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	c.Start(ctx)
	srv := httptest.NewServer(api.NewServer(api.Config{
		Coordinator: c, StaticDir: cfg.StaticDir, Addr: "127.0.0.1:0",
		Version: "test", AuthToken: token,
	}).Handler())
	t.Cleanup(func() {
		srv.Close()
		c.Stop()
		cancel()
	})
	return srv
}

func TestOperatorAuthIsDisabledByDefault(t *testing.T) {
	srv := newAuthTestServer(t, "")
	res, err := srv.Client().Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var config struct {
		AuthRequired bool `json:"authRequired"`
	}
	if err := json.NewDecoder(res.Body).Decode(&config); err != nil {
		t.Fatal(err)
	}
	if config.AuthRequired {
		t.Fatal("config reported authRequired with no operator token configured")
	}
}

func TestOperatorTokenGuardsPrivilegedREST(t *testing.T) {
	const token = "operator-token-for-tests-0123456789"
	srv := newAuthTestServer(t, token)
	client := &http.Client{Timeout: 10 * time.Second}
	bearer := map[string]string{"Authorization": "Bearer " + token}

	configRes, err := client.Get(srv.URL + "/api/config")
	if err != nil {
		t.Fatal(err)
	}
	defer configRes.Body.Close()
	var config struct {
		AuthRequired bool `json:"authRequired"`
	}
	if err := json.NewDecoder(configRes.Body).Decode(&config); err != nil {
		t.Fatal(err)
	}
	if !config.AuthRequired {
		t.Fatal("config did not report authRequired")
	}

	health := request(t, client, http.MethodGet, srv.URL+"/api/health", nil, nil)
	if health.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", health.StatusCode)
	}
	health.Body.Close()

	unauthCheck := request(t, client, http.MethodGet, srv.URL+"/api/auth/check", nil, nil)
	if unauthCheck.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated check status = %d, want 401", unauthCheck.StatusCode)
	}
	if got := unauthCheck.Header.Get("WWW-Authenticate"); got != "Bearer" {
		t.Fatalf("WWW-Authenticate = %q, want Bearer", got)
	}
	unauthCheck.Body.Close()

	unauthCreate := request(t, client, http.MethodPost, srv.URL+"/api/sessions", map[string]string{"label": "blocked"}, nil)
	if unauthCreate.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated create status = %d, want 401", unauthCreate.StatusCode)
	}
	unauthCreate.Body.Close()

	wrongCreate := request(t, client, http.MethodPost, srv.URL+"/api/sessions", map[string]string{"label": "blocked"},
		map[string]string{"Authorization": "Bearer wrong-token"})
	if wrongCreate.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong-token create status = %d, want 401", wrongCreate.StatusCode)
	}
	wrongCreate.Body.Close()

	check := request(t, client, http.MethodGet, srv.URL+"/api/auth/check", nil, bearer)
	if check.StatusCode != http.StatusOK {
		t.Fatalf("authenticated check status = %d, want 200", check.StatusCode)
	}
	check.Body.Close()

	created := request(t, client, http.MethodPost, srv.URL+"/api/sessions", map[string]string{"label": "auth"}, bearer)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("authenticated create status = %d, want 201", created.StatusCode)
	}
	sess := decodeResponse[createdSession](t, created)

	stateWithoutOperator := request(t, client, http.MethodGet, srv.URL+"/api/sessions/"+sess.Code+"/state", nil,
		map[string]string{"X-Swarm-Host-Token": sess.HostToken})
	if stateWithoutOperator.StatusCode != http.StatusUnauthorized {
		t.Fatalf("state without operator token status = %d, want 401", stateWithoutOperator.StatusCode)
	}
	stateWithoutOperator.Body.Close()

	stateWithoutHost := request(t, client, http.MethodGet, srv.URL+"/api/sessions/"+sess.Code+"/state", nil, bearer)
	if stateWithoutHost.StatusCode != http.StatusUnauthorized {
		t.Fatalf("state without host token status = %d, want 401", stateWithoutHost.StatusCode)
	}
	stateWithoutHost.Body.Close()

	headers := map[string]string{
		"Authorization":      "Bearer " + token,
		"X-Swarm-Host-Token": sess.HostToken,
	}
	state := request(t, client, http.MethodGet, srv.URL+"/api/sessions/"+sess.Code+"/state", nil, headers)
	if state.StatusCode != http.StatusOK {
		t.Fatalf("authenticated state status = %d, want 200", state.StatusCode)
	}
	state.Body.Close()

	events := request(t, client, http.MethodGet, srv.URL+"/api/events?session="+sess.Code+"&limit=1", nil, headers)
	if events.StatusCode != http.StatusOK {
		t.Fatalf("authenticated events status = %d, want 200", events.StatusCode)
	}
	events.Body.Close()
}
