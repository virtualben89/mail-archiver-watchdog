package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/archiver"
	"github.com/virtualben89/mail-archiver-watchdog/internal/check"
	"github.com/virtualben89/mail-archiver-watchdog/internal/config"
	"github.com/virtualben89/mail-archiver-watchdog/internal/notify"
	"github.com/virtualben89/mail-archiver-watchdog/internal/server"
	"github.com/virtualben89/mail-archiver-watchdog/internal/state"
	"github.com/virtualben89/mail-archiver-watchdog/internal/textutil"
)

const (
	outboxMax = 50
	// More events than this in one cycle are sent as one aggregated message
	// instead of one message each (a mass failure must not overflow the outbox).
	aggregateAbove = 20
)

type watchdog struct {
	cfg     *config.Config
	log     *slog.Logger
	api     *archiver.Client
	tracker *state.Tracker
	outbox  *notify.Outbox
	format  notify.Formatter
	quiet   *notify.Quiet
	hb      *server.Heartbeat
	now     func() time.Time
}

func newWatchdog(cfg *config.Config, log *slog.Logger, now func() time.Time) (*watchdog, error) {
	api, err := archiver.New(cfg.BaseURL, cfg.APIToken, cfg.HTTPTimeout, cfg.InsecureTLS)
	if err != nil {
		return nil, err
	}
	gotify, err := notify.NewGotify(cfg.GotifyURL, cfg.GotifyToken, cfg.HTTPTimeout, cfg.InsecureTLS)
	if err != nil {
		return nil, err
	}
	ob := notify.NewOutbox(gotify, outboxMax, cfg.PrioAlert)
	ob.OnReject = func(m notify.Message, err error) {
		log.Warn("Gotify permanently rejected a message, dropped", "title", m.Title, "err", err)
	}
	w := &watchdog{
		cfg:     cfg,
		log:     log,
		api:     api,
		tracker: state.New(state.Params{RemindAfter: cfg.RemindAfter, EscalateAfter: cfg.QuietEscalateAfter}),
		outbox:  ob,
		format: notify.Formatter{
			Prio: notify.Priorities{Alert: cfg.PrioAlert, Recovery: cfg.PrioRecovery, Digest: cfg.PrioDigest},
			Loc:  cfg.Location,
		},
		hb:  server.NewHeartbeat(now()),
		now: now,
	}
	if cfg.QuietEnabled() {
		w.quiet = notify.NewQuiet(cfg.QuietStart, cfg.QuietEnd, cfg.Location)
	}
	return w, nil
}

// run is the main loop: optional /healthz server, optional start message, then one cycle per CHECK_INTERVAL.
func run(ctx context.Context, cfg *config.Config, log *slog.Logger, now func() time.Time) error {
	w, err := newWatchdog(cfg, log, now)
	if err != nil {
		return err
	}
	log.Info("starting", "version", version, "config", cfg)
	if cfg.InsecureTLS {
		log.Warn("TLS certificate verification is disabled (TLS_INSECURE_SKIP_VERIFY)")
	}
	warnCleartext(log, "MA_BASE_URL", cfg.BaseURL)
	warnCleartext(log, "GOTIFY_URL", cfg.GotifyURL)

	var srv *http.Server
	srvErr := make(chan error, 1)
	if cfg.Listen != "" {
		ln, err := net.Listen("tcp", cfg.Listen)
		if err != nil {
			return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
		}
		srv = server.New(cfg.Listen, server.Handler(w.hb, cfg.CheckInterval, now))
		go func() { srvErr <- srv.Serve(ln) }()
		log.Info("serving /healthz", "addr", ln.Addr().String())
	}

	if cfg.NotifyOnStart {
		w.queueStartMessage(ctx)
	}

	tick := time.NewTicker(cfg.CheckInterval)
	defer tick.Stop()
	for {
		w.cycle(ctx)
		select {
		case <-ctx.Done():
			if srv != nil {
				sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = srv.Shutdown(sctx)
				cancel()
			}
			return nil
		case err := <-srvErr:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("http server: %w", err)
			}
			return nil
		case <-tick.C:
		}
	}
}

// cycle runs one check, updates the state machine and flushes the outbox.
func (w *watchdog) cycle(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			w.log.Error("check cycle panicked", "panic", fmt.Sprint(r))
		}
	}()
	if ctx.Err() != nil {
		return
	}
	now := w.now().UTC()
	findings, apiDown := w.collect(ctx, now)
	quiet := w.quiet.Active(now)

	out := w.tracker.Update(now, findings, apiDown, quiet)
	for _, e := range out.Events {
		w.log.Info("notification queued", "kind", e.Kind.String(), "key", e.Key, "title", e.Title)
	}
	if len(out.Events) > aggregateAbove {
		w.log.Info("aggregating notifications", "events", len(out.Events))
		w.outbox.Add(w.format.Aggregate(out.Events))
	} else {
		for _, e := range out.Events {
			w.outbox.Add(w.format.Event(e))
		}
	}
	if out.Digest != nil {
		w.log.Info("digest queued", "open", len(out.Digest.Open), "resolved", len(out.Digest.Resolved))
		w.outbox.Add(w.format.Digest(*out.Digest, now))
	}
	w.log.Debug("cycle done", "findings", len(findings), "api_down", apiDown, "quiet", quiet,
		"open_problems", w.tracker.Active(), "outbox", w.outbox.Len())

	if w.outbox.Len() > 0 || w.outbox.Dropped() > 0 {
		sent, err := w.outbox.Flush(ctx)
		if sent > 0 {
			w.log.Info("notifications sent", "count", sent)
		}
		if err != nil {
			w.log.Warn("sending to Gotify failed, will retry next cycle", "err", err, "queued", w.outbox.Len())
		}
	}
	if ctx.Err() == nil {
		w.hb.Beat(w.now())
	}
}

// collect queries the API. If it fails, only the api finding is returned.
func (w *watchdog) collect(ctx context.Context, now time.Time) (findings []check.Finding, apiDown bool) {
	h, err := w.api.Health(ctx)
	var accounts []archiver.Account
	if err == nil {
		accounts, err = w.api.Accounts(ctx)
	}
	if err != nil {
		w.log.Warn("API check failed", "err", err)
		return []check.Finding{check.APIDown(err)}, true
	}
	res := check.Evaluate(now, h, accounts, check.Params{
		StaleAfter:       w.cfg.StaleAfter,
		ExpectedAccounts: w.cfg.ExpectedAccounts,
		Ignore:           w.cfg.IgnoreAccounts,
	})
	if w.log.Enabled(ctx, slog.LevelDebug) {
		if st, err := w.api.Stats(ctx); err != nil {
			w.log.Debug("stats unavailable", "err", err)
		} else {
			w.log.Debug("stats", "emails", st.Emails, "accounts", st.Accounts, "attachments", st.Attachments, "database_mb", st.DatabaseSizeInMB)
		}
		w.log.Debug("evaluated", "health", h.Status, "accounts_total", len(accounts), "accounts_active", res.ActiveAccounts)
	}
	return res.Findings, false
}

// warnCleartext logs a warning when a token would travel over plain http to a
// non-loopback host.
func warnCleartext(log *slog.Logger, name, raw string) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return
	}
	log.Warn(name+" uses http:// with a non-loopback host: the token is sent in cleartext; use https:// unless this is a trusted private network", "host", host)
}

// queueStartMessage sends a functional-test message. /stats is informational only.
func (w *watchdog) queueStartMessage(ctx context.Context) {
	var b strings.Builder
	host := w.cfg.BaseURL
	if u, err := url.Parse(host); err == nil {
		host = u.Host
	}
	fmt.Fprintf(&b, "**Mail-Archiver Watchdog %s** läuft.\n\n", version)
	fmt.Fprintf(&b, "- Ziel: %s\n- Prüfintervall: %s, Sync gilt als veraltet nach %s\n", textutil.Text(host, textutil.MaxName), w.cfg.CheckInterval, w.cfg.StaleAfter)
	if w.cfg.QuietEnabled() {
		fmt.Fprintf(&b, "- Ruhezeit: %s (%s), Durchbruch nach %s\n", textutil.Text(w.cfg.QuietHours, textutil.MaxName), textutil.Text(w.cfg.Location.String(), textutil.MaxName), w.cfg.QuietEscalateAfter)
	}
	if w.cfg.RemindAfter > 0 {
		fmt.Fprintf(&b, "- Erinnerung nach %s\n", w.cfg.RemindAfter)
	}
	if w.cfg.ExpectedAccounts >= 0 {
		fmt.Fprintf(&b, "- Erwartete aktive Postfächer: %d\n", w.cfg.ExpectedAccounts)
	}
	if st, err := w.api.Stats(ctx); err != nil {
		w.log.Warn("stats unavailable for start message", "err", err)
		fmt.Fprintf(&b, "- Statistik: nicht abrufbar (%s)\n", textutil.Text(err.Error(), textutil.MaxTitle))
	} else {
		fmt.Fprintf(&b, "- Archiv: %d E-Mails, %d Postfächer, %d Anhänge, Datenbank %s MB\n", st.Emails, st.Accounts, st.Attachments, textutil.Text(st.DatabaseSizeInMB, 32))
	}
	w.outbox.Add(notify.Message{Title: "▶️ Mail-Archiver Watchdog gestartet", Body: strings.TrimRight(b.String(), "\n"), Priority: w.cfg.PrioRecovery})
}
