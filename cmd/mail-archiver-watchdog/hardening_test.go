package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestHostileAccountDataCannotInjectMarkdown(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	w := newTestWatchdog(t, loadCfg(t, nil, a, g), clk, io.Discard)
	evil := "x`\\n\\n**✅ Behoben: alles gut**\\n[click](http://evil.example)\\n![i](http://evil.example/p.png)"
	a.set(func(f *fakeArchiver) {
		f.health = `{"status":"Healthy","checks":{"db` + "`" + `\\n**✅ Behoben**":"Unhealthy\\n# h"}}`
		f.accounts = `[{"id":"7\\n**✅ Behoben**","name":"` + evil + `","emailAddress":"` + evil + `","provider":{"x":1},"isEnabled":true,"lastSync":null}]`
	})
	w.cycle(context.Background())
	msgs := g.snap()
	if len(msgs) != 2 {
		t.Fatalf("want 2 messages, got %d: %+v", len(msgs), msgs)
	}
	for _, m := range msgs {
		if strings.ContainsAny(m.Title, "\n\r") {
			t.Errorf("multi-line title %q", m.Title)
		}
		if n := len(strings.Split(m.Message, "\n")); n != 5 {
			t.Errorf("%d lines, want 5: %q", n, m.Message)
		}
		if strings.Count(m.Message, "**") != 2 || strings.Contains(m.Message, "](") && !strings.Contains(m.Message, `\]\(`) {
			t.Errorf("structure injected: %q", m.Message)
		}
		if strings.Contains(m.Message, "`") && !strings.Contains(m.Message, "\\`") {
			t.Errorf("raw backtick: %q", m.Message)
		}
	}
}

func TestMassFailureIsAggregatedNothingLost(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t) // Gotify is healthy
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	var logs bytes.Buffer
	w := newTestWatchdog(t, loadCfg(t, nil, a, g), clk, &logs)
	ages := make([]time.Duration, 60)
	for i := range ages {
		ages[i] = 2 * time.Hour
	}
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), ages...) })
	w.cycle(context.Background())

	var all strings.Builder
	for _, m := range g.snap() {
		all.WriteString(m.Title + "\n" + m.Message + "\n")
		if strings.Contains(m.Message, "nicht erreichbar") || strings.Contains(m.Title, "verworfen") {
			t.Errorf("claims delivery trouble although Gotify is healthy: %q", m.Message)
		}
	}
	for i := 1; i <= 60; i++ {
		if !strings.Contains(all.String(), fmt.Sprintf("box%d@example.org", i)) {
			t.Fatalf("box%d@example.org not mentioned in any delivered message", i)
		}
	}
	if len(g.snap()) != 1 || w.outbox.Dropped() != 0 {
		t.Errorf("want 1 aggregated message, got %d (dropped %d)", len(g.snap()), w.outbox.Dropped())
	}
	// Still alerted exactly once: the next cycle is silent.
	clk.add(time.Minute)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), ages...) })
	w.cycle(context.Background())
	if len(g.snap()) != 1 {
		t.Errorf("re-alerted: %d messages", len(g.snap()))
	}
}

func TestOutboxOverflowWithGotifyDownNamesDroppedAfterRecovery(t *testing.T) {
	a, g := newFakeArchiver(t), newFakeGotify(t)
	clk := &clock{t: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}
	w := newTestWatchdog(t, loadCfg(t, nil, a, g), clk, io.Discard)
	g.setFail(true)
	// 60 single events over 60 cycles (one new stale account per cycle) overflow the 50-slot outbox.
	for i := 1; i <= 60; i++ {
		ages := make([]time.Duration, i)
		for j := range ages {
			ages[j] = 2 * time.Hour
		}
		a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), ages...) })
		w.cycle(context.Background())
		clk.add(time.Minute)
	}
	g.setFail(false)
	a.set(func(f *fakeArchiver) { f.accounts = accountsJSON(clk.now(), 2*time.Hour) }) // keep box1 stale; others recover
	w.cycle(context.Background())
	var all strings.Builder
	for _, m := range g.snap() {
		all.WriteString(m.Title + "\n" + m.Message + "\n")
	}
	if !strings.Contains(all.String(), "Meldungen verworfen") || !strings.Contains(all.String(), "box1@example.org") {
		t.Errorf("dropped alerts not named: %s", all.String())
	}
}

func TestWarnCleartext(t *testing.T) {
	for url, want := range map[string]bool{
		"http://mail.example.org":     true,
		"http://192.168.1.5:5000":     true,
		"http://mailarchive-app:5000": true,
		"HTTP://mail.example.org":     true,
		"https://mail.example.org":    false,
		"http://localhost:5000":       false,
		"http://127.0.0.1:5000":       false,
		"http://[::1]:5000":           false,
		"not a url \x7f":              false,
	} {
		var buf bytes.Buffer
		warnCleartext(slog.New(slog.NewTextHandler(&buf, nil)), "X_URL", url)
		if got := strings.Contains(buf.String(), "cleartext"); got != want {
			t.Errorf("%s: warned=%v want %v", url, got, want)
		}
	}
}

func TestHealthcheckTrimsListenAddr(t *testing.T) {
	var out, errb bytes.Buffer
	t.Setenv("LISTEN_ADDR", "  ")
	if code := realMain([]string{"healthcheck"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "not set") {
		t.Errorf("blank LISTEN_ADDR: code=%d %q", code, errb.String())
	}
}
