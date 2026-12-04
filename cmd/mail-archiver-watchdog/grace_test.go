package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
)

// graceWatchdog builds a watchdog whose sleep advances the fake clock instead of
// waiting; onSleep (optional) runs before each simulated pause with the call number.
func graceWatchdog(t *testing.T, extra map[string]string, a *fakeArchiver, g *fakeGotify, log io.Writer, onSleep func(n int)) (*watchdog, *clock, *int) {
	t.Helper()
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	cfg := loadCfg(t, extra, a, g)
	w := newTestWatchdog(t, cfg, clk, log)
	sleeps := new(int)
	w.sleep = func(ctx context.Context, d time.Duration) bool {
		*sleeps++
		if onSleep != nil {
			onSleep(*sleeps)
		}
		clk.add(d)
		return ctx.Err() == nil
	}
	return w, clk, sleeps
}

func TestStartupGraceAPIComesUpNoAlert(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	var buf bytes.Buffer
	var mu sync.Mutex
	lw := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) })
	a.set(func(f *fakeArchiver) { f.status = 503 }) // proxy up, backend not ready
	w, clk, sleeps := graceWatchdog(t, map[string]string{"STARTUP_GRACE": "60s", "CHECK_INTERVAL": "5m", "NOTIFY_ON_START": "true"}, a, g, lw, func(n int) {
		if n == 3 { // API becomes healthy after two failed retries
			a.set(func(f *fakeArchiver) { f.status = 0 })
		}
	})
	ctx := context.Background()

	w.waitForAPI(ctx)
	if *sleeps != 3 {
		t.Fatalf("sleeps = %d, want 3", *sleeps)
	}
	if got := clk.now().Sub(w.start); got != 15*time.Second {
		t.Errorf("waited %s, want 15s (3 x 5s)", got)
	}
	w.queueStartMessage(ctx)
	w.cycle(ctx)

	wantTitles(t, g, "▶️ Mail-Archiver Watchdog gestartet")
	if m := g.snap()[0].Message; !strings.Contains(m, "48210 E-Mails") || strings.Contains(m, "nicht abrufbar") {
		t.Errorf("start message lacks stats: %q", m)
	}
	mu.Lock()
	defer mu.Unlock()
	if n := strings.Count(buf.String(), "API not reachable yet, retrying (startup grace)"); n != 3 {
		t.Errorf("retry log lines = %d, want 3\n%s", n, buf.String())
	}
}

func TestStartupGraceExpiresThenSingleAlert(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	a.srv.Close() // connection refused
	w, clk, sleeps := graceWatchdog(t, map[string]string{"STARTUP_GRACE": "30s", "CHECK_INTERVAL": "5m"}, a, g, io.Discard, nil)
	ctx := context.Background()

	w.waitForAPI(ctx)
	if *sleeps != 6 {
		t.Errorf("sleeps = %d, want 6", *sleeps)
	}
	if got := clk.now().Sub(w.start); got != 30*time.Second {
		t.Errorf("waited %s, want exactly the grace of 30s", got)
	}
	wantTitles(t, g) // nothing during the wait
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Mail-Archiver API nicht erreichbar")
	clk.add(5 * time.Minute)
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Mail-Archiver API nicht erreichbar") // still exactly one
}

func TestStartupGraceRetryPauseCappedByRemainingGrace(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	a.set(func(f *fakeArchiver) { f.status = 500 })
	var pauses []time.Duration
	w, clk, _ := graceWatchdog(t, map[string]string{"STARTUP_GRACE": "7s", "CHECK_INTERVAL": "5m"}, a, g, io.Discard, nil)
	inner := w.sleep
	w.sleep = func(ctx context.Context, d time.Duration) bool { pauses = append(pauses, d); return inner(ctx, d) }
	w.waitForAPI(context.Background())
	if len(pauses) != 2 || pauses[0] != 5*time.Second || pauses[1] != 2*time.Second {
		t.Errorf("pauses = %v, want [5s 2s]", pauses)
	}
	if clk.now().Sub(w.start) != 7*time.Second {
		t.Errorf("clock = %s", clk.now().Sub(w.start))
	}
}

func TestStartupGraceZeroIsImmediate(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	a.set(func(f *fakeArchiver) { f.status = 500 })
	w, _, sleeps := graceWatchdog(t, map[string]string{"STARTUP_GRACE": "0"}, a, g, io.Discard, nil)
	ctx := context.Background()
	w.waitForAPI(ctx)
	if *sleeps != 0 || len(a.authList()) != 0 {
		t.Fatalf("grace 0 must not probe or wait: sleeps=%d requests=%d", *sleeps, len(a.authList()))
	}
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Mail-Archiver API nicht erreichbar")
}

func TestStartupGraceNotGatedByHealthFindings(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	w, clk, sleeps := graceWatchdog(t, map[string]string{"STARTUP_GRACE": "60s"}, a, g, io.Discard, nil)
	a.set(func(f *fakeArchiver) {
		f.health = `{"status":"Unhealthy","checks":{"database":"Healthy","sync":"Unhealthy"}}`
		f.accounts = accountsJSON(clk.now(), 3*time.Hour)
	})
	ctx := context.Background()
	w.waitForAPI(ctx)
	if *sleeps != 0 {
		t.Fatalf("reachable API must not wait, sleeps = %d", *sleeps)
	}
	w.cycle(ctx)
	wantTitles(t, g, "🚨 Sync veraltet", "🚨 Health-Check \"sync\"")
}

func TestStartupGraceKeepsHeartbeatAlive(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	a.set(func(f *fakeArchiver) { f.status = 500 })
	w, clk, _ := graceWatchdog(t, map[string]string{"STARTUP_GRACE": "10m", "CHECK_INTERVAL": "10s"}, a, g, io.Discard, nil)
	w.sleep = func(ctx context.Context, d time.Duration) bool {
		clk.add(d)
		if age := clk.now().Sub(w.hb.Last()); age >= 2*w.cfg.CheckInterval {
			t.Errorf("heartbeat age %s would make /healthz stale", age)
			return false
		}
		return true
	}
	w.waitForAPI(context.Background())
}

func TestStartupGraceCancelReturnsPromptly(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	a.set(func(f *fakeArchiver) { f.status = 500 })
	cfg := loadCfg(t, map[string]string{"STARTUP_GRACE": "10m", "NOTIFY_ON_START": "true", "CHECK_INTERVAL": "1s"}, a, g)
	var buf bytes.Buffer
	var mu sync.Mutex
	lw := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return buf.Write(p) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(lw, nil)), time.Now) }()
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(buf.String(), "startup grace")
	})
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("run did not stop during the startup grace")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("shutdown took %s", d)
	}
	wantTitles(t, g) // neither start message nor alert
}
