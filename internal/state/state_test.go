package state

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/check"
	"github.com/virtualben89/mail-archiver-watchdog/internal/textutil"
)

var t0 = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func at(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }

func f(keys ...string) []check.Finding {
	var out []check.Finding
	for _, k := range keys {
		out = append(out, check.Finding{Key: k, Title: "T " + k, Detail: "D " + k})
	}
	return out
}

func kinds(o Output) []string {
	var s []string
	for _, e := range o.Events {
		s = append(s, e.Kind.String()+":"+e.Key)
	}
	return s
}

func eq(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestResolvedBufferIsCapped(t *testing.T) {
	tr := New(Params{EscalateAfter: time.Hour})
	var fs []check.Finding
	for i := 0; i < MaxResolved+37; i++ {
		fs = append(fs, check.Finding{Key: fmt.Sprintf("account:%d", i), Title: "t", Detail: "d"})
	}
	t0 := time.Date(2026, 12, 3, 22, 30, 0, 0, time.UTC)
	tr.Update(t0, fs, false, true) // quiet: buffered, nothing pushed
	tr.Update(t0.Add(time.Minute), nil, false, true)
	if len(tr.resolved) != MaxResolved || tr.overflow != 37 {
		t.Fatalf("resolved=%d overflow=%d", len(tr.resolved), tr.overflow)
	}
	out := tr.Update(t0.Add(2*time.Minute), nil, false, false)
	if out.Digest == nil || len(out.Digest.Resolved) != MaxResolved || out.Digest.ResolvedMore != 37 || tr.overflow != 0 {
		t.Fatalf("digest=%+v", out.Digest)
	}
}

func TestFindingTextIsCapped(t *testing.T) {
	tr := New(Params{EscalateAfter: time.Hour})
	long := strings.Repeat("x", 100000)
	out := tr.Update(time.Now(), []check.Finding{{Key: "k", Title: long, Detail: "a\nb" + long}}, false, false)
	e := out.Events[0]
	if len([]rune(e.Title)) > textutil.MaxTitle || len([]rune(e.Detail)) > textutil.MaxTitle || strings.Contains(e.Detail, "\n") {
		t.Fatalf("not capped/cleaned: %d %d", len(e.Title), len(e.Detail))
	}
}

func TestNewOngoingResolved(t *testing.T) {
	tr := New(Params{})
	eq(t, kinds(tr.Update(at(0), f("a"), false, false)), "alert:a")
	eq(t, kinds(tr.Update(at(5), f("a"), false, false))) // ongoing: silent
	eq(t, kinds(tr.Update(at(10), f("a", "b"), false, false)), "alert:b")
	o := tr.Update(at(15), f("b"), false, false)
	eq(t, kinds(o), "recovery:a")
	if o.Events[0].FirstSeen != at(0) || o.Events[0].Now != at(15) {
		t.Errorf("event times: %+v", o.Events[0])
	}
	eq(t, kinds(tr.Update(at(20), nil, false, false)), "recovery:b")
	if tr.Active() != 0 {
		t.Errorf("active = %d", tr.Active())
	}
	eq(t, kinds(tr.Update(at(25), nil, false, false)))
	// Returns after recovery: new alert again.
	eq(t, kinds(tr.Update(at(30), f("a"), false, false)), "alert:a")
}

func TestReminder(t *testing.T) {
	tr := New(Params{RemindAfter: 2 * time.Hour})
	tr.Update(at(0), f("a"), false, false)
	eq(t, kinds(tr.Update(at(119), f("a"), false, false)))
	eq(t, kinds(tr.Update(at(120), f("a"), false, false)), "reminder:a")
	eq(t, kinds(tr.Update(at(121), f("a"), false, false)))
	eq(t, kinds(tr.Update(at(239), f("a"), false, false)))
	eq(t, kinds(tr.Update(at(240), f("a"), false, false)), "reminder:a")
	// Off by default.
	tr = New(Params{})
	tr.Update(at(0), f("a"), false, false)
	eq(t, kinds(tr.Update(at(24*60), f("a"), false, false)))
}

func TestDetailRefreshed(t *testing.T) {
	tr := New(Params{RemindAfter: time.Minute})
	tr.Update(at(0), f("a"), false, false)
	o := tr.Update(at(5), []check.Finding{{Key: "a", Title: "new title", Detail: "new detail"}}, false, false)
	if len(o.Events) != 1 || o.Events[0].Detail != "new detail" || o.Events[0].Title != "new title" {
		t.Errorf("%+v", o.Events)
	}
}

func TestAPIDownFreezesOthers(t *testing.T) {
	tr := New(Params{})
	tr.Update(at(0), f("account:1", "count"), false, false)
	// API goes down: only the api finding, the others are frozen (no recovery!).
	o := tr.Update(at(5), f("api"), true, false)
	eq(t, kinds(o), "alert:api")
	if tr.Active() != 3 {
		t.Errorf("active = %d, want 3", tr.Active())
	}
	// Still down, a frozen key does not recover and new keys are not raised.
	eq(t, kinds(tr.Update(at(10), f("api", "health:db"), true, false)))
	if tr.Active() != 3 {
		t.Errorf("health:db must not be raised while API is down")
	}
	// API back, account:1 still bad, count fixed: api recovers, count recovers, account:1 stays silent.
	o = tr.Update(at(15), f("account:1"), false, false)
	eq(t, kinds(o), "recovery:api", "recovery:count")
}

func TestFrozenKeyNotAlertedAfterAPIReturns(t *testing.T) {
	tr := New(Params{})
	tr.Update(at(0), f("api"), true, false)
	o := tr.Update(at(5), f("account:1"), false, false)
	eq(t, kinds(o), "recovery:api", "alert:account:1")
}

func TestQuietBuffersAndDigest(t *testing.T) {
	tr := New(Params{EscalateAfter: 60 * time.Minute})
	// Night: new problems are buffered.
	eq(t, kinds(tr.Update(at(0), f("a", "b"), false, true)))
	eq(t, kinds(tr.Update(at(30), f("a", "b"), false, true)))
	// b resolves while quiet and was never pushed: digest line later, no recovery.
	o := tr.Update(at(40), f("a"), false, true)
	eq(t, kinds(o))
	if o.Digest != nil {
		t.Fatal("no digest during quiet hours")
	}
	// Window ends: one digest with a open and b resolved.
	o = tr.Update(at(50), f("a"), false, false)
	eq(t, kinds(o))
	if o.Digest == nil || len(o.Digest.Open) != 1 || o.Digest.Open[0].Key != "a" ||
		len(o.Digest.Resolved) != 1 || o.Digest.Resolved[0].Key != "b" || o.Digest.Resolved[0].ResolvedAt != at(40) {
		t.Fatalf("digest = %+v", o.Digest)
	}
	// Digest is sent once.
	if o = tr.Update(at(55), f("a"), false, false); o.Digest != nil || len(o.Events) != 0 {
		t.Errorf("second digest/events: %+v", o)
	}
	// a was pushed via digest, so its recovery is pushed.
	eq(t, kinds(tr.Update(at(60), nil, false, false)), "recovery:a")
}

func TestQuietResolvedBeforeEndOnlyInDigest(t *testing.T) {
	tr := New(Params{EscalateAfter: time.Hour})
	tr.Update(at(0), f("a"), false, true)
	tr.Update(at(10), nil, false, true)
	o := tr.Update(at(20), nil, false, false)
	if o.Digest == nil || len(o.Digest.Open) != 0 || len(o.Digest.Resolved) != 1 || len(o.Events) != 0 {
		t.Fatalf("%+v", o)
	}
}

func TestQuietEscalation(t *testing.T) {
	tr := New(Params{EscalateAfter: 60 * time.Minute, RemindAfter: 30 * time.Minute})
	tr.Update(at(0), f("a"), false, true)
	eq(t, kinds(tr.Update(at(59), f("a"), false, true)))
	eq(t, kinds(tr.Update(at(60), f("a"), false, true)), "alert:a") // breaks through
	eq(t, kinds(tr.Update(at(75), f("a"), false, true)))
	eq(t, kinds(tr.Update(at(90), f("a"), false, true)), "reminder:a") // old enough, remind due
	// An escalated alarm recovers during quiet hours: pushed immediately.
	o := tr.Update(at(100), nil, false, true)
	eq(t, kinds(o), "recovery:a")
	if o.Digest != nil {
		t.Error("recovery must not also go to the digest")
	}
}

func TestQuietReminderNeedsAge(t *testing.T) {
	// Alert pushed before quiet hours (age 10 min), reminder due during the night but problem is young.
	tr := New(Params{EscalateAfter: time.Hour, RemindAfter: 15 * time.Minute})
	tr.Update(at(0), f("a"), false, false)
	eq(t, kinds(tr.Update(at(20), f("a"), false, true))) // remind due but age 20m < 60m
	eq(t, kinds(tr.Update(at(60), f("a"), false, true)), "reminder:a")
}

func TestQuietEscalateZeroBreaksThroughImmediately(t *testing.T) {
	tr := New(Params{EscalateAfter: 0})
	eq(t, kinds(tr.Update(at(0), f("a"), false, true)), "alert:a")
}

func TestQuietPushedRecoveryDuringQuietFromEarlierAlert(t *testing.T) {
	tr := New(Params{EscalateAfter: time.Hour})
	tr.Update(at(0), f("a"), false, false) // pushed in daytime
	eq(t, kinds(tr.Update(at(5), nil, false, true)), "recovery:a")
}

func TestNewProblemOutsideQuietWhileDigestPending(t *testing.T) {
	tr := New(Params{EscalateAfter: time.Hour})
	tr.Update(at(0), f("a"), false, true)
	o := tr.Update(at(30), f("a", "b"), false, false)
	eq(t, kinds(o), "alert:b")
	if o.Digest == nil || len(o.Digest.Open) != 1 || o.Digest.Open[0].Key != "a" {
		t.Fatalf("digest = %+v", o.Digest)
	}
}
