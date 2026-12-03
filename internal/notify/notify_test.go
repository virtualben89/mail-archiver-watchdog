package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/state"
)

func TestGotifySendPayload(t *testing.T) {
	var got struct {
		key, ctype, path string
		body             map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.key, got.ctype, got.path = r.Header.Get("X-Gotify-Key"), r.Header.Get("Content-Type"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got.body)
		_, _ = w.Write([]byte(`{"id":1,"appid":1,"message":"x","title":"t","priority":8,"date":"2026-12-03T22:00:00Z"}`))
	}))
	defer srv.Close()
	g, err := NewGotify(srv.URL+"/gotify/", "app-token", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Send(context.Background(), Message{Title: "T", Body: "**B**", Priority: 8}); err != nil {
		t.Fatal(err)
	}
	if got.key != "app-token" || got.ctype != "application/json" || got.path != "/gotify/message" {
		t.Errorf("request: %+v", got)
	}
	if got.body["title"] != "T" || got.body["message"] != "**B**" || got.body["priority"] != float64(8) {
		t.Errorf("body: %v", got.body)
	}
	cd := got.body["extras"].(map[string]any)["client::display"].(map[string]any)
	if cd["contentType"] != "text/markdown" {
		t.Errorf("extras: %v", got.body["extras"])
	}
}

func TestGotifyErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"Unauthorized","errorCode":401,"errorDescription":"you need to provide a valid access token or user credentials to access this api"}`))
	}))
	g, _ := NewGotify(srv.URL, "tok-secret", time.Second, false)
	err := g.Send(context.Background(), Message{Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") || !strings.Contains(err.Error(), "Unauthorized") {
		t.Fatalf("err = %v", err)
	}
	url := srv.URL
	srv.Close()
	g, _ = NewGotify(url, "tok-secret", time.Second, false)
	err = g.Send(context.Background(), Message{Title: "t"})
	if err == nil || strings.Contains(err.Error(), url) || strings.Contains(err.Error(), "tok-secret") || strings.Contains(err.Error(), "/message") {
		t.Fatalf("unreachable error leaks: %v", err)
	}
}

func TestGotifyDoesNotFollowRedirects(t *testing.T) {
	hit := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	g, _ := NewGotify(srv.URL, "t", time.Second, false)
	if err := g.Send(context.Background(), Message{Title: "t"}); err == nil {
		t.Error("redirect must be an error")
	}
	if hit {
		t.Error("redirect target contacted")
	}
}

type fakeSender struct {
	fail bool
	sent []Message
}

func (f *fakeSender) Send(_ context.Context, m Message) error {
	if f.fail {
		return errors.New("down")
	}
	f.sent = append(f.sent, m)
	return nil
}

func TestOutboxRetryKeepsOrder(t *testing.T) {
	fs := &fakeSender{fail: true}
	o := NewOutbox(fs, 10, 5)
	o.Add(Message{Title: "1"})
	o.Add(Message{Title: "2"})
	if n, err := o.Flush(context.Background()); err == nil || n != 0 || o.Len() != 2 {
		t.Fatalf("n=%d err=%v len=%d", n, err, o.Len())
	}
	fs.fail = false
	o.Add(Message{Title: "3"})
	n, err := o.Flush(context.Background())
	if err != nil || n != 3 || o.Len() != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if fs.sent[0].Title != "1" || fs.sent[1].Title != "2" || fs.sent[2].Title != "3" {
		t.Errorf("order: %+v", fs.sent)
	}
}

func TestOutboxOverflowSummarises(t *testing.T) {
	fs := &fakeSender{fail: true}
	o := NewOutbox(fs, 3, 7)
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		o.Add(Message{Title: s})
	}
	if o.Len() != 3 || o.Dropped() != 2 {
		t.Fatalf("len=%d dropped=%d", o.Len(), o.Dropped())
	}
	fs.fail = false
	if _, err := o.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fs.sent) != 4 || !strings.Contains(fs.sent[0].Body, "2 ältere") || fs.sent[0].Priority != 7 {
		t.Fatalf("sent: %+v", fs.sent)
	}
	if fs.sent[1].Title != "c" || fs.sent[3].Title != "e" || o.Dropped() != 0 {
		t.Errorf("sent: %+v", fs.sent)
	}
}

func TestOutboxPartialFailure(t *testing.T) {
	calls := 0
	s := senderFunc(func(Message) error {
		calls++
		if calls == 2 {
			return errors.New("boom")
		}
		return nil
	})
	o := NewOutbox(s, 5, 1)
	o.Add(Message{Title: "1"})
	o.Add(Message{Title: "2"})
	o.Add(Message{Title: "3"})
	n, err := o.Flush(context.Background())
	if err == nil || n != 1 || o.Len() != 2 {
		t.Fatalf("n=%d err=%v len=%d", n, err, o.Len())
	}
}

type senderFunc func(Message) error

func (f senderFunc) Send(_ context.Context, m Message) error { return f(m) }

func TestFormat(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Berlin")
	f := Formatter{Prio: Priorities{Alert: 8, Recovery: 4, Digest: 5}, Loc: loc}
	first := time.Date(2026, 12, 3, 21, 0, 0, 0, time.UTC) // 22:00 Berlin
	now := first.Add(2*time.Hour + 5*time.Minute)
	ev := state.Event{Key: "account:1", Title: "Sync veraltet: a@x.org", Detail: "Detail", FirstSeen: first, Now: now}

	ev.Kind = state.Alert
	m := f.Event(ev)
	if m.Priority != 8 || !strings.HasPrefix(m.Title, "🚨 ") || !strings.Contains(m.Body, "03.12.2026 22:00") {
		t.Errorf("alert: %+v", m)
	}
	ev.Kind = state.Reminder
	if m = f.Event(ev); m.Priority != 8 || !strings.Contains(m.Body, "2 Std. 5 Min.") {
		t.Errorf("reminder: %+v", m)
	}
	ev.Kind = state.Recovery
	if m = f.Event(ev); m.Priority != 4 || !strings.HasPrefix(m.Title, "✅ Behoben") || !strings.Contains(m.Body, "2 Std. 5 Min.") {
		t.Errorf("recovery: %+v", m)
	}
	d := f.Digest(state.Digest{
		Open:     []state.Item{{Title: "Offen", Detail: "x", FirstSeen: first}},
		Resolved: []state.Item{{Title: "Sync veraltet: b@x.org", FirstSeen: first, ResolvedAt: now}},
	}, now)
	if d.Priority != 5 || !strings.Contains(d.Body, "war: Sync veraltet: b@x.org (behoben") || !strings.Contains(d.Body, "Offen") {
		t.Errorf("digest: %+v", d)
	}
	d = f.Digest(state.Digest{Resolved: []state.Item{{Title: "x", FirstSeen: first, ResolvedAt: now}}}, now)
	if !strings.Contains(d.Title, "alles behoben") {
		t.Errorf("digest title: %q", d.Title)
	}
}

func TestDur(t *testing.T) {
	for in, want := range map[time.Duration]string{
		10 * time.Second: "unter 1 Min.", 5 * time.Minute: "5 Min.", 65 * time.Minute: "1 Std. 5 Min.", 50 * time.Hour: "2 Tage 2 Std.",
	} {
		if got := dur(in); got != want {
			t.Errorf("dur(%s) = %q, want %q", in, got, want)
		}
	}
}
