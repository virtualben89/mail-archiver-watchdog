package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/config"
)

const (
	maToken = "ma-token-SECRET-0123456789"
	gToken  = "gotify-token-SECRET-abcdef"
)

// fakeArchiver reproduces the real payload formats of Mail-Archiver API v1.
type fakeArchiver struct {
	mu       sync.Mutex
	status   int // 0 = 200
	health   string
	accounts string
	auths    []string
	srv      *httptest.Server
}

func newFakeArchiver(t *testing.T) *fakeArchiver {
	f := &fakeArchiver{
		health:   `{"status":"Healthy","checks":{"database":"Healthy","sync":"Healthy"}}`,
		accounts: `[]`,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeArchiver) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+maToken {
		w.WriteHeader(401)
		// A hostile/echoing server must not get the token into our logs.
		_, _ = fmt.Fprintf(w, `{"error":"bad token %s"}`, r.Header.Get("Authorization"))
		return
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	switch r.URL.Path {
	case "/api/v1/health":
		_, _ = io.WriteString(w, f.health)
	case "/api/v1/accounts":
		_, _ = io.WriteString(w, f.accounts)
	case "/api/v1/stats":
		_, _ = io.WriteString(w, `{"emails":48210,"accounts":3,"attachments":9120,"databaseSizeInMB":"812.37"}`)
	default:
		w.WriteHeader(404)
	}
}

func (f *fakeArchiver) set(fn func(f *fakeArchiver)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

type gotifyMsg struct {
	Title    string         `json:"title"`
	Message  string         `json:"message"`
	Priority int            `json:"priority"`
	Extras   map[string]any `json:"extras"`
}

// fakeGotify reproduces POST /message with X-Gotify-Key.
type fakeGotify struct {
	mu   sync.Mutex
	fail bool
	msgs []gotifyMsg
	srv  *httptest.Server
}

func newFakeGotify(t *testing.T) *fakeGotify {
	g := &fakeGotify{}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/message" {
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("X-Gotify-Key") != gToken || g.fail {
			w.WriteHeader(401)
			_, _ = fmt.Fprintf(w, `{"error":"Unauthorized","errorCode":401,"errorDescription":"key %s rejected"}`, r.Header.Get("X-Gotify-Key"))
			return
		}
		var m gotifyMsg
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			w.WriteHeader(400)
			return
		}
		g.msgs = append(g.msgs, m)
		_, _ = fmt.Fprintf(w, `{"id":%d,"appid":1,"message":%q,"title":%q,"priority":%d,"date":"2026-12-03T22:00:00Z"}`, len(g.msgs), m.Message, m.Title, m.Priority)
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGotify) titles() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var s []string
	for _, m := range g.msgs {
		s = append(s, m.Title)
	}
	return s
}

func (g *fakeGotify) snap() []gotifyMsg {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]gotifyMsg(nil), g.msgs...)
}

func (f *fakeArchiver) authList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.auths...)
}

func (g *fakeGotify) setFail(v bool) { g.mu.Lock(); g.fail = v; g.mu.Unlock() }

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func loadCfg(t *testing.T, extra map[string]string, a *fakeArchiver, g *fakeGotify) *config.Config {
	t.Helper()
	m := map[string]string{
		"MA_BASE_URL": a.srv.URL, "MA_API_TOKEN": maToken,
		"GOTIFY_URL": g.srv.URL, "GOTIFY_TOKEN": gToken,
		"STALE_AFTER": "45m", "CHECK_INTERVAL": "1s", "EXPECTED_ACCOUNTS": "",
	}
	for k, v := range extra {
		m[k] = v
	}
	cfg, err := config.Load(config.Env{Getenv: func(k string) string { return m[k] }, ReadFile: func(string) ([]byte, error) { return nil, io.EOF }})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func syncStr(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000") }

func accountsJSON(now time.Time, ages ...time.Duration) string {
	var parts []string
	for i, a := range ages {
		ls := "null"
		if a >= 0 {
			ls = `"` + syncStr(now.Add(-a)) + `"`
		}
		parts = append(parts, fmt.Sprintf(`{"id":%d,"name":"Box %d","emailAddress":"box%d@example.org","provider":"IMAP","isEnabled":true,"lastSync":%s}`, i+1, i+1, i+1, ls))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func newTestWatchdog(t *testing.T, cfg *config.Config, clk *clock, logBuf io.Writer) *watchdog {
	t.Helper()
	lvl := &slog.HandlerOptions{Level: slog.LevelDebug}
	w, err := newWatchdog(cfg, slog.New(slog.NewTextHandler(logBuf, lvl)), clk.now)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func wantTitles(t *testing.T, g *fakeGotify, prefixes ...string) {
	t.Helper()
	got := g.titles()
	if len(got) != len(prefixes) {
		t.Fatalf("messages = %q, want prefixes %q", got, prefixes)
	}
	for i := range got {
		if !strings.HasPrefix(got[i], prefixes[i]) {
			t.Fatalf("message %d = %q, want prefix %q (all: %q)", i, got[i], prefixes[i], got)
		}
	}
}

func TestAlertAndRecoveryFlow(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	w := newTestWatchdog(t, loadCfg(t, nil, a, g), clk, io.Discard)
	ctx := context.Background()

	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 5*time.Minute, 10*time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g) // healthy: silent

	// Box 2 stops syncing.
	clk.add(time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 5*time.Minute, 50*time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync veraltet: box2@example.org")
	m := g.snap()[0]
	if m.Priority != 8 || !strings.Contains(m.Message, "box2@example.org") {
		t.Errorf("alert payload: %+v", m)
	}
	if cd, _ := m.Extras["client::display"].(map[string]any); cd["contentType"] != "text/markdown" {
		t.Errorf("extras: %v", m.Extras)
	}

	// Ongoing: no repeat.
	clk.add(5 * time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 5*time.Minute, 55*time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g, "🚨 ")

	// Recovered.
	clk.add(5 * time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 5*time.Minute, time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g, "🚨 ", "✅ Behoben: Sync veraltet: box2@example.org")
	if g.snap()[1].Priority != 4 {
		t.Errorf("recovery priority = %d", g.snap()[1].Priority)
	}
	for _, auth := range a.authList() {
		if auth != "Bearer "+maToken {
			t.Errorf("unexpected auth header %q", auth)
		}
	}
}

func TestHealthCheckAndNeverSynced(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	w := newTestWatchdog(t, loadCfg(t, map[string]string{"EXPECTED_ACCOUNTS": "3"}, a, g), clk, io.Discard)
	a.set(func(f *fakeArchiver) {
		f.health = `{"status":"Unhealthy","checks":{"database":"Healthy","sync":"Unhealthy"}}`
		f.accounts = accountsJSON(clk.now(), time.Minute, -1)
	})
	w.cycle(context.Background())
	wantTitles(t, g, "🚨 Postfach nie synchronisiert", "🚨 Anzahl", "🚨 Health-Check \"sync\"")
}

func TestAPIDownFreezesAndRecovers(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	w := newTestWatchdog(t, loadCfg(t, nil, a, g), clk, io.Discard)
	ctx := context.Background()

	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 2*time.Hour) })
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync veraltet")

	// API answers 500: only the api alert; the stale mailbox is frozen, no recovery for it.
	clk.add(5 * time.Minute)
	a.set(func(f *fakeArchiver) { f.status = 500 })
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync", "🚨 Mail-Archiver API nicht erreichbar")
	clk.add(5 * time.Minute)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync", "🚨 Mail-Archiver API")

	// 401 is reported under the same key but with the auth wording; stays silent while still down.
	a.set(func(f *fakeArchiver) { f.status = 401 })
	clk.add(5 * time.Minute)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync", "🚨 Mail-Archiver API")

	// API back, mailbox still stale (and now older): only the api recovery.
	a.set(func(f *fakeArchiver) { f.status = 0; f.accounts = accountsJSON(clk.now(), 3*time.Hour) })
	clk.add(5 * time.Minute)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync", "🚨 Mail-Archiver API", "✅ Behoben: Mail-Archiver API")
}

func TestAPIUnreachable(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	cfg := loadCfg(t, nil, a, g)
	a.srv.Close()
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	w := newTestWatchdog(t, cfg, clk, io.Discard)
	w.cycle(context.Background())
	wantTitles(t, g, "🚨 Mail-Archiver API nicht erreichbar")
	if strings.Contains(g.snap()[0].Message, a.srv.URL) {
		t.Error("alert leaks the API URL")
	}
}

func TestGotifyDownRetriesNextCycle(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	w := newTestWatchdog(t, loadCfg(t, nil, a, g), clk, io.Discard)
	ctx := context.Background()
	g.setFail(true)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 2*time.Hour) })
	w.cycle(ctx)
	wantTitles(t, g)
	if w.outbox.Len() != 1 {
		t.Fatalf("outbox = %d", w.outbox.Len())
	}
	// Problem recovers while Gotify is still down: both messages stay queued, in order.
	clk.add(5 * time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g)
	if w.outbox.Len() != 2 {
		t.Fatalf("outbox = %d", w.outbox.Len())
	}
	g.setFail(false)
	clk.add(5 * time.Minute)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync", "✅ Behoben")
	if w.outbox.Len() != 0 {
		t.Errorf("outbox = %d", w.outbox.Len())
	}
}

func TestQuietHoursDigestAndEscalation(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	loc, _ := time.LoadLocation("Europe/Berlin")
	cfg := loadCfg(t, map[string]string{"TZ": "Europe/Berlin", "QUIET_HOURS": "22:00-06:00", "QUIET_ESCALATE_AFTER": "60m"}, a, g)
	clk := &clock{t: time.Date(2026, 12, 3, 22, 30, 0, 0, loc)}
	w := newTestWatchdog(t, cfg, clk, io.Discard)
	ctx := context.Background()

	// 22:30: two problems appear, both buffered.
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 2*time.Hour, 2*time.Hour) })
	w.cycle(ctx)
	wantTitles(t, g)
	// 23:00: box 2 recovers before anyone is told: only a digest line later.
	clk.add(30 * time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 2*time.Hour, time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g)
	// 23:30: box 1 has been broken for 60 minutes: breaks through.
	clk.add(30 * time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 3*time.Hour, time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync veraltet: box1@")
	// 02:00: the escalated alarm recovers at night: pushed immediately with recovery priority.
	clk.t = time.Date(2026, 12, 4, 2, 0, 0, 0, loc)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), time.Minute, time.Minute) })
	w.cycle(ctx)
	wantTitles(t, g, "🚨 ", "✅ Behoben: Sync veraltet: box1@")
	if g.snap()[1].Priority != 4 {
		t.Errorf("night recovery priority = %d", g.snap()[1].Priority)
	}
	// 05:59: still quiet, nothing new.
	clk.t = time.Date(2026, 12, 4, 5, 59, 0, 0, loc)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 ", "✅ ")
	// 06:00: window over: digest with the buffered, already-resolved box 2.
	clk.t = time.Date(2026, 12, 4, 6, 0, 0, 0, loc)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 ", "✅ ", "📋 ")
	d := g.snap()[2]
	if d.Priority != 5 || !strings.Contains(d.Message, "war: Sync veraltet: box2@example.org (behoben") {
		t.Errorf("digest: %+v", d)
	}
	// Nothing more afterwards.
	clk.add(time.Hour)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 ", "✅ ", "📋 ")
}

func TestQuietDigestWithOpenProblem(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	loc, _ := time.LoadLocation("Europe/Berlin")
	cfg := loadCfg(t, map[string]string{"TZ": "Europe/Berlin", "QUIET_HOURS": "22:00-06:00"}, a, g)
	clk := &clock{t: time.Date(2026, 12, 3, 23, 0, 0, 0, loc)}
	w := newTestWatchdog(t, cfg, clk, io.Discard)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 2*time.Hour) })
	w.cycle(context.Background())
	clk.t = time.Date(2026, 12, 4, 6, 0, 0, 0, loc)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 9*time.Hour) })
	w.cycle(context.Background())
	wantTitles(t, g, "📋 ")
	if !strings.Contains(g.snap()[0].Message, "Noch offen") {
		t.Errorf("digest: %q", g.snap()[0].Message)
	}
	// Its recovery is pushed because the digest counted as a push.
	clk.add(10 * time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), time.Minute) })
	w.cycle(context.Background())
	wantTitles(t, g, "📋 ", "✅ ")
}

func TestTokensNeverInLogs(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	var buf bytes.Buffer
	var mu sync.Mutex
	lw := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) })
	cfg := loadCfg(t, map[string]string{"NOTIFY_ON_START": "true", "TLS_INSECURE_SKIP_VERIFY": "true"}, a, g)
	log := slog.New(slog.NewJSONHandler(lw, &slog.HandlerOptions{Level: slog.LevelDebug}))
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, log, clk.now) }()
	waitFor(t, func() bool { return len(g.titles()) >= 1 }) // start message
	// Provoke every error path while debug logging is on: API 401 echoing the header, Gotify 401 echoing the key.
	a.set(func(f *fakeArchiver) { f.status = 401 })
	g.setFail(true)
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(buf.String(), "sending to Gotify failed")
	})
	a.srv.CloseClientConnections()
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Also a wrong token on both sides.
	bad := loadCfg(t, map[string]string{"MA_API_TOKEN": "wrong-ma-token-XYZ", "GOTIFY_TOKEN": "wrong-gotify-token-XYZ"}, a, g)
	w := newTestWatchdog(t, bad, clk, lw)
	w.cycle(context.Background())

	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if len(out) < 200 {
		t.Fatalf("expected substantial debug output, got %q", out)
	}
	for _, secret := range []string{maToken, gToken, "wrong-ma-token-XYZ", "wrong-gotify-token-XYZ"} {
		if strings.Contains(out, secret) {
			t.Fatalf("token %q leaked into the log:\n%s", secret, out)
		}
	}
	for _, m := range g.snap() {
		if strings.Contains(m.Message+m.Title, maToken) || strings.Contains(m.Message+m.Title, gToken) {
			t.Error("token leaked into a Gotify message")
		}
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func TestRunEndToEnd(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	addr := freeAddr(t)
	cfg := loadCfg(t, map[string]string{"NOTIFY_ON_START": "true", "STALE_AFTER": "1m", "LISTEN_ADDR": addr}, a, g)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(time.Now(), 10*time.Minute) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Now) }()

	waitFor(t, func() bool { return len(g.titles()) >= 2 })
	got := g.titles()
	if !strings.HasPrefix(got[0], "▶️ Mail-Archiver Watchdog gestartet") || !strings.HasPrefix(got[1], "🚨 Sync veraltet") {
		t.Fatalf("messages: %q", got)
	}
	if !strings.Contains(g.snap()[0].Message, "48210 E-Mails") || !strings.Contains(g.snap()[0].Message, "812.37 MB") {
		t.Errorf("start message lacks stats: %q", g.snap()[0].Message)
	}

	// /healthz and the healthcheck subcommand.
	resp, err := http.Get("http://" + addr + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("healthz: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	t.Setenv("LISTEN_ADDR", addr)
	if code := realMain([]string{"healthcheck"}, io.Discard, io.Discard); code != 0 {
		t.Errorf("healthcheck exit = %d", code)
	}

	// Fix it: recovery arrives.
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(time.Now(), 5*time.Second) })
	waitFor(t, func() bool { return len(g.titles()) >= 3 })
	if !strings.HasPrefix(g.titles()[2], "✅ Behoben") {
		t.Errorf("messages: %q", g.titles())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop on cancel")
	}
	if _, err := http.Get("http://" + addr + "/healthz"); err == nil {
		t.Error("server should be down after shutdown")
	}
}

func TestRunFailsWhenPortBusy(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer func() { _ = l.Close() }()
	cfg := loadCfg(t, map[string]string{"LISTEN_ADDR": l.Addr().String()}, a, g)
	err := run(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), time.Now)
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("err = %v", err)
	}
}

func TestRealMainConfigErrorExitsNonZero(t *testing.T) {
	for _, k := range []string{"MA_BASE_URL", "MA_API_TOKEN", "MA_API_TOKEN_FILE", "GOTIFY_URL", "GOTIFY_TOKEN", "GOTIFY_TOKEN_FILE"} {
		t.Setenv(k, "")
	}
	var errBuf bytes.Buffer
	if code := realMain(nil, io.Discard, &errBuf); code == 0 {
		t.Fatal("exit code must be != 0")
	}
	for _, w := range []string{"MA_BASE_URL is required", "GOTIFY_URL is required"} {
		if !strings.Contains(errBuf.String(), w) {
			t.Errorf("stderr lacks %q: %s", w, errBuf.String())
		}
	}
}

func TestRealMainVersionAndUsage(t *testing.T) {
	var out bytes.Buffer
	if code := realMain([]string{"version"}, &out, io.Discard); code != 0 || !strings.Contains(out.String(), "mail-archiver-watchdog") {
		t.Errorf("version: %d %q", code, out.String())
	}
	if code := realMain([]string{"bogus"}, io.Discard, io.Discard); code != 2 {
		t.Errorf("bogus exit = %d", code)
	}
}

func TestHealthcheckSubcommand(t *testing.T) {
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	if code := healthcheck(addr, io.Discard); code != 0 {
		t.Errorf("200: exit = %d", code)
	}
	status = 503
	if code := healthcheck(addr, io.Discard); code != 1 {
		t.Errorf("503: exit = %d", code)
	}
	if code := healthcheck("", io.Discard); code != 1 {
		t.Errorf("unset: exit = %d", code)
	}
	if code := healthcheck("127.0.0.1:1", io.Discard); code != 1 {
		t.Errorf("refused: exit = %d", code)
	}
}

func TestHealthURL(t *testing.T) {
	for in, want := range map[string]string{
		":8080":          "http://127.0.0.1:8080/healthz",
		"0.0.0.0:8080":   "http://127.0.0.1:8080/healthz",
		"[::]:9000":      "http://127.0.0.1:9000/healthz",
		"127.0.0.1:1234": "http://127.0.0.1:1234/healthz",
		"[::1]:1234":     "http://[::1]:1234/healthz",
	} {
		got, err := healthURL(in)
		if err != nil || got != want {
			t.Errorf("%s -> %q %v, want %q", in, got, err, want)
		}
	}
	if _, err := healthURL("8080"); err == nil {
		t.Error("want error for missing port")
	}
}
