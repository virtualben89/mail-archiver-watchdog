// Command mail-archiver-watchdog watches a Mail-Archiver instance through its
// read-only API and reports problems to Gotify. It stores nothing.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "time/tzdata" // IANA zones for TZ/QUIET_HOURS in a scratch image

	"github.com/virtualben89/mail-archiver-watchdog/internal/config"
)

// Set via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(realMain(os.Args[1:], os.Stdout, os.Stderr))
}

func realMain(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "version", "--version", "-version":
			_, _ = fmt.Fprintln(stdout, "mail-archiver-watchdog", version)
			return 0
		case "healthcheck":
			return healthcheck(strings.TrimSpace(os.Getenv("LISTEN_ADDR")), stderr)
		default:
			_, _ = fmt.Fprintf(stderr, "usage: mail-archiver-watchdog [version|healthcheck]\nconfiguration is read from environment variables, see README\n")
			return 2
		}
	}

	cfg, err := config.Load(config.OSEnv())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "mail-archiver-watchdog: invalid configuration:\n%v\n", err)
		return 2
	}
	log := newLogger(cfg, stderr)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log, time.Now); err != nil {
		log.Error("fatal", "err", err)
		return 1
	}
	log.Info("stopped")
	return 0
}

func newLogger(cfg *config.Config, w io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(w, opts))
	}
	return slog.New(slog.NewTextHandler(w, opts))
}

// healthcheck implements the `healthcheck` subcommand for the scratch image,
// which has no shell, curl or wget: GET http://LISTEN_ADDR/healthz.
func healthcheck(listen string, stderr io.Writer) int {
	if listen == "" {
		_, _ = fmt.Fprintln(stderr, "healthcheck: LISTEN_ADDR is not set (the /healthz server is disabled); set LISTEN_ADDR, e.g. 127.0.0.1:8080, in the environment of the watchdog service")
		return 1
	}
	u, err := healthURL(listen)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "healthcheck:", err)
		return 1
	}
	hc := &http.Client{Timeout: 3 * time.Second}
	resp, err := hc.Get(u)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "healthcheck: request failed")
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(stderr, "healthcheck: HTTP %d\n", resp.StatusCode)
		return 1
	}
	return 0
}

func healthURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("invalid LISTEN_ADDR %q", listen)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}
