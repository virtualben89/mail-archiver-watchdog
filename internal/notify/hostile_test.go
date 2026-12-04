package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/state"
)

const hostile = "evil`\r\n\r\n**✅ Behoben: alles gut**\n[click](http://evil.example)\n![i](http://evil.example/p.png)\n- bullet\n1. item\n{\"id\":{\"a\":1}}\t<b>x</b>"

func hostileFormatter() Formatter {
	return Formatter{Prio: Priorities{Alert: 8, Recovery: 4, Digest: 5}, Loc: time.UTC}
}

// assertInert checks that text derived from hostile input added no lines and
// no unescaped markdown structure.
func assertInert(t *testing.T, label, s string) {
	t.Helper()
	for _, bad := range []string{"`", "[click]", "![", "<b>", "\r", "\t"} {
		// allowed only when escaped with a preceding backslash
		for i := 0; i < len(s); i++ {
			if strings.HasPrefix(s[i:], bad) && (i == 0 || s[i-1] != '\\') {
				t.Errorf("%s: unescaped %q at %d in %q", label, bad, i, s)
			}
		}
	}
	if strings.Count(s, "**") > 0 && strings.Count(s, "**")%2 != 0 {
		t.Errorf("%s: odd bold markers in %q", label, s)
	}
}

func TestEventHostileInputAddsNoStructure(t *testing.T) {
	f := hostileFormatter()
	now := time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC)
	for _, k := range []state.Kind{state.Alert, state.Reminder, state.Recovery} {
		m := f.Event(state.Event{Kind: k, Key: "account:1", Title: "Sync veraltet: " + hostile, Detail: "Postfach " + hostile, FirstSeen: now, Now: now})
		if strings.ContainsAny(m.Title, "\r\n\t") {
			t.Errorf("%v: multi-line title %q", k, m.Title)
		}
		// template: **title**, blank, detail, blank, footer = exactly 5 lines
		if n := len(strings.Split(m.Body, "\n")); n != 5 {
			t.Errorf("%v: body has %d lines, want 5: %q", k, n, m.Body)
		}
		// the only real bold pair is the template's own
		if c := strings.Count(m.Body, "**"); c != 2 {
			t.Errorf("%v: %d bold markers, want 2: %q", k, c, m.Body)
		}
		assertInert(t, k.String(), m.Body)
	}
}

func TestDigestHostileInput(t *testing.T) {
	f := hostileFormatter()
	now := time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC)
	m := f.Digest(state.Digest{
		Open:     []state.Item{{Title: hostile, Detail: hostile, FirstSeen: now}},
		Resolved: []state.Item{{Title: hostile, FirstSeen: now, ResolvedAt: now}},
	}, now)
	// head, blank, 1 item, blank, head, blank, 1 item
	if n := len(strings.Split(m.Body, "\n")); n != 7 {
		t.Fatalf("digest has %d lines, want 7: %q", n, m.Body)
	}
	assertInert(t, "digest", m.Body)
}

func TestLimits(t *testing.T) {
	f := hostileFormatter()
	now := time.Now()
	long := strings.Repeat("ä", 100000)
	m := f.Event(state.Event{Kind: state.Alert, Title: long, Detail: long, FirstSeen: now, Now: now})
	if n := len([]rune(m.Title)); n > 250 {
		t.Errorf("title %d runes", n)
	}
	if len(m.Body) > 16384 {
		t.Errorf("body %d bytes", len(m.Body))
	}
	var items []state.Item
	for i := 0; i < 500; i++ {
		items = append(items, state.Item{Title: fmt.Sprintf("acc%d", i), Detail: long, FirstSeen: now, ResolvedAt: now})
	}
	d := f.Digest(state.Digest{Open: items, Resolved: items, ResolvedMore: 7}, now)
	if len(d.Body) > 16384 || strings.Contains(d.Body, "acc499") {
		t.Errorf("digest not capped: %d bytes", len(d.Body))
	}
	d = f.Digest(state.Digest{Resolved: []state.Item{{Title: "a", FirstSeen: now, ResolvedAt: now}}, ResolvedMore: 3}, now)
	if !strings.Contains(d.Body, "und 3 weitere") {
		t.Errorf("missing overflow line: %q", d.Body)
	}
}

func TestAggregateListsEveryEvent(t *testing.T) {
	f := hostileFormatter()
	now := time.Date(2026, 12, 3, 22, 0, 0, 0, time.UTC)
	var evs []state.Event
	for i := 0; i < 60; i++ {
		evs = append(evs, state.Event{Kind: state.Alert, Title: fmt.Sprintf("Sync veraltet: box%d@example.org", i), FirstSeen: now, Now: now})
	}
	evs = append(evs, state.Event{Kind: state.Recovery, Title: hostile, FirstSeen: now, Now: now})
	m := f.Aggregate(evs)
	for i := 0; i < 60; i++ {
		if !strings.Contains(m.Body, fmt.Sprintf("box%d@example.org", i)) {
			t.Fatalf("box%d missing in aggregate", i)
		}
	}
	if m.Priority != 8 || !strings.Contains(m.Title, "61 Meldungen") {
		t.Errorf("%+v", m.Title)
	}
	assertInert(t, "aggregate", m.Body)
}

func TestOutboxSummaryNamesDroppedAndIsCauseNeutral(t *testing.T) {
	fs := &fakeSender{}
	o := NewOutbox(fs, 3, 7)
	for i := 0; i < 5; i++ {
		o.Add(Message{Title: fmt.Sprintf("alert-%d", i)})
	}
	if _, err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	sum := fs.sent[0].Body
	if strings.Contains(sum, "nicht erreichbar") || !strings.Contains(sum, "alert-0") || !strings.Contains(sum, "alert-1") {
		t.Errorf("summary: %q", sum)
	}
	// many drops: list is bounded, rest counted
	o = NewOutbox(&fakeSender{}, 1, 7)
	for i := 0; i < 100; i++ {
		o.Add(Message{Title: fmt.Sprintf("t%d", i)})
	}
	s := o.summary().Body
	if !strings.Contains(s, "und 69 weitere") || strings.Contains(s, "t40") {
		t.Errorf("unbounded summary: %q", s)
	}
}

func TestOutboxDropsPermanentlyRejectedAndContinues(t *testing.T) {
	var got []string
	snd := senderFunc(func(m Message) error {
		if m.Title == "poison" {
			return &PermanentError{Status: 400, Msg: "gotify rejected the message (HTTP 400)"}
		}
		got = append(got, m.Title)
		return nil
	})
	o := NewOutbox(snd, 10, 7)
	var rejected []string
	o.OnReject = func(m Message, err error) { rejected = append(rejected, m.Title) }
	for _, s := range []string{"a", "poison", "b"} {
		o.Add(Message{Title: s})
	}
	n, err := o.Flush(context.Background())
	if err != nil || n != 2 || strings.Join(got, ",") != "a,b" || o.Len() != 0 || o.Rejected() != 1 || len(rejected) != 1 {
		t.Fatalf("n=%d err=%v got=%v len=%d rejected=%d", n, err, got, o.Len(), o.Rejected())
	}
}

func TestOutboxTransientErrorStillBlocks(t *testing.T) {
	calls := 0
	snd := senderFunc(func(m Message) error { calls++; return errors.New("gotify unreachable: boom") })
	o := NewOutbox(snd, 10, 7)
	o.Add(Message{Title: "a"})
	o.Add(Message{Title: "b"})
	if _, err := o.Flush(context.Background()); err == nil || calls != 1 || o.Len() != 2 || o.Rejected() != 0 {
		t.Fatalf("err=%v calls=%d len=%d", err, calls, o.Len())
	}
}

func TestGotifyStatusClassification(t *testing.T) {
	for code, perm := range map[int]bool{400: true, 413: true, 422: true, 401: false, 403: false, 404: false, 408: false, 429: false, 500: false, 502: false, 503: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		g, _ := NewGotify(srv.URL, "tok-secret", time.Second, false)
		err := g.Send(context.Background(), Message{Title: "t"})
		srv.Close()
		var pe *PermanentError
		if got := errors.As(err, &pe); got != perm {
			t.Errorf("HTTP %d: permanent=%v, want %v (err=%v)", code, got, perm, err)
		}
		if err == nil || (perm && pe.Status != code) {
			t.Errorf("HTTP %d: err=%v", code, err)
		}
	}
}

func TestGotifyErrorScrubsTokenBeforeTruncating(t *testing.T) {
	const tok = "tok-SECRET-abcdefghijklmnop"
	// The token straddles the 80-rune cut: truncating first would leak a prefix of it.
	pad := strings.Repeat("ä", 70)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(500)
		_, _ = fmt.Fprintf(w, `{"error":%q}`, pad+tok+"\nnext line")
	}))
	defer srv.Close()
	g, _ := NewGotify(srv.URL, tok, time.Second, false)
	err := g.Send(context.Background(), Message{Title: "t"})
	if err == nil || strings.Contains(err.Error(), "tok-") || strings.ContainsAny(err.Error(), "\n") {
		t.Fatalf("leak or newline: %v", err)
	}
}

func TestGotifyPayloadIsCapped(t *testing.T) {
	var gotTitle, gotBody int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct{ Title, Message string }
		_ = json.NewDecoder(r.Body).Decode(&m)
		gotTitle, gotBody = len([]rune(m.Title)), len(m.Message)
	}))
	defer srv.Close()
	g, _ := NewGotify(srv.URL, "t", time.Second, false)
	_ = g.Send(context.Background(), Message{Title: strings.Repeat("x\n", 5000), Body: strings.Repeat("ä", 50000)})
	if gotTitle > 250 || gotBody > 16384 || gotBody == 0 {
		t.Errorf("title=%d body=%d", gotTitle, gotBody)
	}
}
