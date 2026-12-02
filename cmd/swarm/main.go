// Command swarm starts the Swarm coordinator and serves the compiled frontend.
// It binds to localhost unless -lan is explicitly provided.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/swarm-project/swarm/internal/api"
	"github.com/swarm-project/swarm/internal/coordinator"
	"github.com/swarm-project/swarm/internal/transport"
	"github.com/swarm-project/swarm/internal/verification"
)

const version = "0.1.0-phase3"

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	lan := flag.Bool("lan", false, "bind to all interfaces and advertise a LAN URL (trusted networks only)")
	static := flag.String("static", "web/dist", "compiled frontend directory")
	sessionTTL := flag.Duration("session-ttl", 4*time.Hour, "session lifetime")
	heartbeat := flag.Duration("heartbeat-timeout", 12*time.Second, "worker heartbeat timeout")
	lease := flag.Duration("lease-timeout", 20*time.Second, "task lease timeout")
	attempts := flag.Int("max-attempts", 3, "maximum attempts per task")
	verify := flag.String("verification", "sampled", "verification mode: structural|sampled|full")
	logLevel := flag.String("log-level", "info", "debug|info|warn|error")
	tlsCert := flag.String("tls-cert", "", "TLS certificate PEM file; requires -tls-key")
	tlsKey := flag.String("tls-key", "", "TLS private key PEM file; requires -tls-cert")
	stateDir := flag.String("state-dir", "", "directory for atomic state snapshots; empty disables persistence")
	authToken := flag.String("auth-token", "", "operator bearer token for privileged REST endpoints; empty disables auth (prefer env or file)")
	authTokenFile := flag.String("auth-token-file", "", "file containing the operator bearer token; empty disables auth")
	flag.Parse()

	level := slog.LevelInfo
	switch strings.ToLower(*logLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	mode, err := verification.ParseMode(*verify)
	if err != nil {
		log.Error("invalid verification mode", "error", err)
		os.Exit(2)
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Error("-tls-cert and -tls-key must be provided together")
		os.Exit(2)
	}
	if *authToken != "" && *authTokenFile != "" {
		log.Error("-auth-token and -auth-token-file are mutually exclusive")
		os.Exit(2)
	}
	operatorToken := ""
	switch {
	case *authToken != "":
		operatorToken = strings.TrimSpace(*authToken)
	case *authTokenFile != "":
		raw, err := os.ReadFile(abs(*authTokenFile))
		if err != nil {
			log.Error("could not read operator token file", "error", err)
			os.Exit(1)
		}
		operatorToken = strings.TrimSpace(string(raw))
	default:
		operatorToken = strings.TrimSpace(os.Getenv("SWARM_AUTH_TOKEN"))
	}
	if (operatorToken == "") && (*authToken != "" || *authTokenFile != "" || os.Getenv("SWARM_AUTH_TOKEN") != "") {
		log.Error("operator token is empty")
		os.Exit(2)
	}
	if len(operatorToken) > 0 && len(operatorToken) < 16 {
		log.Warn("operator token is short; use a high-entropy value")
	}
	tlsEnabled := *tlsCert != ""
	scheme := "http"
	if tlsEnabled {
		scheme = "https"
	}
	bindAddr := *addr
	if *lan {
		bindAddr = "0.0.0.0:" + portOf(*addr)
	}
	lanURL := ""
	if *lan {
		ip, err := lanAddress()
		if err != nil {
			log.Error("could not determine LAN address", "error", err)
			os.Exit(1)
		}
		lanURL = fmt.Sprintf("%s://%s:%s", scheme, ip, portOf(*addr))
	}

	cfg := coordinator.DefaultConfig()
	cfg.Addr = bindAddr
	cfg.StaticDir = *static
	cfg.LAN = *lan
	cfg.SessionTTL = *sessionTTL
	cfg.HeartbeatTimeout = *heartbeat
	cfg.LeaseTimeout = *lease
	cfg.MaxAttempts = *attempts
	cfg.Verification = mode
	cfg.StateDir = *stateDir
	cfg.Hub = transport.DefaultConfig()
	if err := cfg.Validate(); err != nil {
		log.Error("invalid coordinator configuration", "error", err)
		os.Exit(2)
	}

	coord := coordinator.New(cfg, log)
	if err := coord.LoadState(); err != nil {
		log.Error("could not restore state", "error", err)
		os.Exit(1)
	}
	server := api.NewServer(api.Config{
		Coordinator: coord, StaticDir: *static, Addr: bindAddr,
		LANURL: lanURL, Version: version, TLS: tlsEnabled, State: cfg.StateDir != "",
		AuthToken: operatorToken,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	coord.Start(ctx)
	defer coord.Stop()

	httpServer := &http.Server{
		Addr:              bindAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("swarm listening", "addr", bindAddr, "scheme", scheme, "lanURL", lanURL,
			"static", abs(*static), "authRequired", operatorToken != "")
		var err error
		if tlsEnabled {
			err = httpServer.ListenAndServeTLS(abs(*tlsCert), abs(*tlsKey))
		} else {
			err = httpServer.ListenAndServe()
		}
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		log.Error("server failed", "error", err)
		if saveErr := coord.SaveState(); saveErr != nil {
			log.Warn("could not save state after server failure", "error", saveErr)
		}
		os.Exit(1)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	log.Info("swarm stopped")
}

func portOf(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "8080"
	}
	return port
}

func lanAddress() (string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.IsLoopback() {
				continue
			}
			if v4 := ip.To4(); v4 != nil {
				return v4.String(), nil
			}
		}
	}
	return "", errors.New("no non-loopback IPv4 interface found")
}

func abs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}
