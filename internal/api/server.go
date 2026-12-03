// Package api exposes the REST surface and serves the compiled frontend. The
// WebSocket endpoint is delegated to the coordinator's transport hub.
package api

import (
	"crypto/subtle"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/swarm-project/swarm/internal/coordinator"
	"github.com/swarm-project/swarm/internal/events"
	"github.com/swarm-project/swarm/internal/jobs"
	"github.com/swarm-project/swarm/internal/metrics"
	"github.com/swarm-project/swarm/internal/protocol"
	"github.com/swarm-project/swarm/internal/session"
)

type Config struct {
	Coordinator *coordinator.Coordinator
	StaticDir   string
	Addr        string
	LANURL      string
	Version     string
	TLS         bool
	State       bool
	// AuthToken is optional. When non-empty, privileged REST endpoints require
	// Authorization: Bearer <token> in addition to session-scoped credentials.
	AuthToken string
}

type Server struct {
	cfg Config
}

func NewServer(cfg Config) *Server { return &Server{cfg: cfg} }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.health)
	mux.HandleFunc("/api/config", s.config)
	mux.HandleFunc("/api/auth/check", s.authCheck)
	mux.HandleFunc("/api/sessions", s.createSession)
	mux.HandleFunc("/api/sessions/", s.sessionRoutes)
	mux.HandleFunc("/api/jobs/", s.jobRoutes)
	mux.HandleFunc("/api/events", s.eventRoutes)
	mux.Handle("/ws", s.cfg.Coordinator.Handler())
	mux.HandleFunc("GET /j/{key}", s.followInvite)
	mux.HandleFunc("/", s.static)
	return withSecurityHeaders(withOperatorAuth(mux, s.cfg.AuthToken), s.cfg.TLS)
}

// withOperatorAuth guards privileged REST endpoints when an operator token is
// configured. Health and config stay public so readiness probes and the host
// login screen can discover that auth is required. Static assets and /ws stay
// public; WebSocket role authentication still uses session tokens.
func withOperatorAuth(next http.Handler, token string) http.Handler {
	if token == "" {
		return next
	}
	expected := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/health" || r.URL.Path == "/api/config" {
			next.ServeHTTP(w, r)
			return
		}
		got := []byte(bearerToken(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(got, expected) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			fail(w, http.StatusUnauthorized, "operator token required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearerToken(header string) string {
	if len(header) < 7 || !strings.EqualFold(header[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(header[7:])
}

func withSecurityHeaders(next http.Handler, tlsEnabled bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if tlsEnabled {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		}
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data: blob:; connect-src 'self' ws: wss:; worker-src 'self' blob:; "+
				"font-src 'self' data:; object-src 'none'; base-uri 'self'")
		next.ServeHTTP(w, r)
	})
}

func inviteBase(addr string, tlsEnabled bool) string {
	scheme := "http"
	if tlsEnabled {
		scheme = "https"
	}
	return scheme + "://" + addr
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "version": s.cfg.Version, "protocol": protocol.Version,
	})
}

func (s *Server) authCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "authRequired": s.cfg.AuthToken != "",
	})
}

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": s.cfg.Version, "protocol": protocol.Version,
		"bindAddr": s.cfg.Addr, "lanURL": s.cfg.LANURL, "tls": s.cfg.TLS,
		"statePersistence": s.cfg.State, "authRequired": s.cfg.AuthToken != "",
		"networkMode": func() string {
			if s.cfg.LANURL == "" {
				return "localhost"
			}
			return "lan"
		}(),
	})
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var body struct {
		Label string `json:"label"`
	}
	if err := decodeBody(r, &body); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(body.Label) > 64 {
		fail(w, http.StatusBadRequest, "label too long")
		return
	}
	sess := s.cfg.Coordinator.CreateSession(body.Label)
	base := s.cfg.LANURL
	if base == "" {
		base = inviteBase(s.cfg.Addr, s.cfg.TLS)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": sess.ID, "code": sess.Code, "label": sess.Label,
		"hostToken": sess.HostToken, "participantToken": sess.ParticipantToken,
		"inviteURL": base + participantPath(sess), "shortInviteURL": base + "/j/" + sess.InviteKey(),
		"createdAt": sess.CreatedAt, "expiresAt": sess.ExpiresAt,
	})
}

func participantPath(sess *session.Session) string {
	return "/join?" + url.Values{"code": {sess.Code}, "token": {sess.ParticipantToken}}.Encode()
}

func (s *Server) followInvite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sess, err := s.cfg.Coordinator.SessionByInviteKey(r.PathValue("key"))
	if err != nil {
		http.Error(w, "This invite is invalid or expired. Ask the host for a new link.", http.StatusNotFound)
		return
	}
	http.Redirect(w, r, participantPath(sess), http.StatusFound)
}

func decodeBody(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func (s *Server) sessionRoutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		fail(w, http.StatusBadRequest, "session code required")
		return
	}
	code := parts[0]
	sess, err := s.cfg.Coordinator.SessionByCode(code)
	if err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			fail(w, http.StatusMethodNotAllowed, "GET required")
			return
		}
		if _, err := s.cfg.Coordinator.AuthorizeHostByCode(code, r.Header.Get("X-Swarm-Host-Token")); err != nil {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, sess.Public())
		return
	}
	if len(parts) == 2 && parts[1] == "state" && r.Method == http.MethodGet {
		if _, err := s.cfg.Coordinator.AuthorizeHostByCode(code, r.Header.Get("X-Swarm-Host-Token")); err != nil {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, s.cfg.Coordinator.Snapshot(sess.ID))
		return
	}
	if len(parts) == 2 && parts[1] == "image" && r.Method == http.MethodPost {
		if _, err := s.cfg.Coordinator.AuthorizeHostByCode(code, r.Header.Get("X-Swarm-Host-Token")); err != nil {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
		data, err := io.ReadAll(r.Body)
		if err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "image exceeds the 10 MiB upload limit")
			return
		}
		img, err := decodeUploadImage(data)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.cfg.Coordinator.StoreImage(sess.ID, img); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"inputHash": img.Hash, "width": img.Width, "height": img.Height,
			"bytes": len(img.Pixels),
		})
		return
	}
	if len(parts) == 2 && parts[1] == "jobs" && r.Method == http.MethodPost {
		hostToken := r.Header.Get("X-Swarm-Host-Token")
		if _, err := s.cfg.Coordinator.AuthorizeHostByCode(code, hostToken); err != nil {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		var p protocol.JobSubmitPayload
		if err := decodeBody(r, &p); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		j, err := s.cfg.Coordinator.SubmitJob(sess.ID, p)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, j.Public())
		return
	}
	fail(w, http.StatusNotFound, "unknown session route")
}

func (s *Server) jobRoutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/jobs/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		fail(w, http.StatusBadRequest, "job id required")
		return
	}
	job, ok := s.cfg.Coordinator.JobByID(parts[0])
	if !ok {
		fail(w, http.StatusNotFound, "unknown job")
		return
	}
	if _, err := s.authorizeJobHost(job, r); err != nil {
		fail(w, http.StatusUnauthorized, err.Error())
		return
	}
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			fail(w, http.StatusMethodNotAllowed, "GET required")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"job": job.Public(), "counts": s.cfg.Coordinator.JobCounts(job.ID),
		})
		return
	}
	if len(parts) == 2 && parts[1] == "results" && r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.cfg.Coordinator.JobResults(job.ID))
		return
	}
	if len(parts) == 2 && parts[1] == "report" && r.Method == http.MethodGet {
		s.report(w, r, job)
		return
	}
	if len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost {
		sess, err := s.authorizeJobHost(job, r)
		if err != nil {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		if err := s.cfg.Coordinator.CancelJob(sess.ID, job.ID); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
		return
	}
	fail(w, http.StatusNotFound, "unknown job route")
}

func (s *Server) report(w http.ResponseWriter, r *http.Request, job *jobs.Job) {
	raw, ok := s.cfg.Coordinator.JobReport(job.ID)
	if !ok {
		fail(w, http.StatusNotFound, "no measurements for job")
		return
	}
	if r.URL.Query().Get("format") != "csv" {
		writeJSON(w, http.StatusOK, map[string]any{
			"job": job.Public(), "counts": s.cfg.Coordinator.JobCounts(job.ID),
			"metrics": json.RawMessage(raw),
		})
		return
	}
	var m metrics.JobMetrics
	if err := json.Unmarshal(raw, &m); err != nil {
		fail(w, http.StatusInternalServerError, "corrupt report")
		return
	}
	header := []string{
		"jobId", "sessionId", "workload", "scheduler", "mode", "verification",
		"status", "tasksCompleted", "wallClockMs", "computeMsTotal", "queueMsTotal",
		"resultMsTotal", "bytesTotal", "retries", "reassigned", "recoveries",
		"verificationMs", "unitsVerified", "mismatches", "worker",
		"workerTasks", "workerWorkUnits",
	}
	rows := [][]string{header}
	base := []string{
		m.JobID, m.SessionID, m.WorkloadID, m.Scheduler, m.Mode, m.VerificationMode,
		string(job.State), strconv.Itoa(m.TasksCompleted), fmtFloat(m.WallClockMs),
		fmtFloat(m.ComputeMsTotal), fmtFloat(m.QueueMsTotal), fmtFloat(m.ResultMsTotal),
		strconv.FormatInt(m.BytesTotal, 10), strconv.Itoa(m.Retries),
		strconv.Itoa(m.Reassigned), strconv.Itoa(m.Recoveries), fmtFloat(m.VerificationMs),
		strconv.Itoa(m.UnitsVerified), strconv.Itoa(m.Mismatches),
	}
	if len(m.WorkerTasks) == 0 {
		rows = append(rows, append(append([]string(nil), base...), "", "0", "0"))
	}
	for worker, tasks := range m.WorkerTasks {
		row := append(append([]string(nil), base...), worker,
			strconv.Itoa(tasks), fmtFloat(m.WorkerWork[worker]))
		rows = append(rows, row)
	}
	WriteCSV(w, rows)
}

func fmtFloat(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }

func (s *Server) authorizeJobHost(job *jobs.Job, r *http.Request) (*session.Session, error) {
	sess, err := s.cfg.Coordinator.SessionByID(job.SessionID)
	if err != nil {
		return nil, fmt.Errorf("invalid host credential")
	}
	return s.cfg.Coordinator.AuthorizeHostByCode(sess.Code, r.Header.Get("X-Swarm-Host-Token"))
}

func (s *Server) eventRoutes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		fail(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	sessionCode := r.URL.Query().Get("session")
	if sessionCode == "" {
		fail(w, http.StatusBadRequest, "session query parameter required")
		return
	}
	sess, err := s.cfg.Coordinator.AuthorizeHostByCode(sessionCode, r.Header.Get("X-Swarm-Host-Token"))
	if err != nil {
		fail(w, http.StatusUnauthorized, err.Error())
		return
	}
	var since uint64
	if raw := r.URL.Query().Get("since"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			fail(w, http.StatusBadRequest, "invalid since")
			return
		}
		since = v
	}
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			fail(w, http.StatusBadRequest, "invalid limit")
			return
		}
		if v > 1000 {
			v = 1000
		}
		limit = v
	}
	recent := s.cfg.Coordinator.RecentEvents(since, limit)
	filtered := make([]events.Event, 0, len(recent))
	for _, e := range recent {
		if e.SessionID == sess.ID {
			filtered = append(filtered, e)
		}
	}
	writeJSON(w, http.StatusOK, filtered)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/ws" {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	dir := s.cfg.StaticDir
	clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	if clean == "." || clean == "" {
		clean = "index.html"
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		fail(w, http.StatusInternalServerError, "invalid static directory")
		return
	}
	target := filepath.Join(root, clean)
	// Never serve outside the compiled frontend directory.
	if rel, err := filepath.Rel(root, target); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		fail(w, http.StatusForbidden, "forbidden")
		return
	}
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		http.ServeFile(w, r, target)
		return
	}
	// SPA fallback.
	index := filepath.Join(dir, "index.html")
	if _, err := os.Stat(index); err == nil {
		http.ServeFile(w, r, index)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, "<h1>Swarm frontend not built</h1><p>Run npm run build in web/.</p>")
}

// WriteCSV is used by the report handler to export measured values only.
func WriteCSV(w http.ResponseWriter, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=swarm-report.csv")
	cw := csv.NewWriter(w)
	_ = cw.WriteAll(rows)
	cw.Flush()
}
