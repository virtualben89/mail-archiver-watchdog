// Package state is the in-memory per-key state machine. Nothing is persisted:
// after a restart a still-existing problem is reported again, on purpose.
package state

import (
	"sort"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/check"
	"github.com/virtualben89/mail-archiver-watchdog/internal/textutil"
)

// Params are the timing rules.
type Params struct {
	RemindAfter   time.Duration // 0 = no reminders
	EscalateAfter time.Duration // quiet hours: push immediately once a problem is this old
}

// Kind is the type of an immediate notification.
type Kind int

// Immediate notification kinds.
const (
	Alert    Kind = iota // new problem
	Reminder             // problem still exists after RemindAfter
	Recovery             // a pushed problem is gone
)

func (k Kind) String() string {
	switch k {
	case Alert:
		return "alert"
	case Reminder:
		return "reminder"
	case Recovery:
		return "recovery"
	}
	return "unknown"
}

// Event is one notification to push right away.
type Event struct {
	Kind      Kind
	Key       string
	Title     string
	Detail    string
	FirstSeen time.Time
	Now       time.Time
}

// Item is one line of a digest.
type Item struct {
	Key        string
	Title      string
	Detail     string
	FirstSeen  time.Time
	ResolvedAt time.Time // zero while the problem still exists
}

// Digest collects what happened while notifications were held back.
type Digest struct {
	Open     []Item // problems that still exist
	Resolved []Item // "war: ... (behoben)", never pushed on their own
	// ResolvedMore counts resolved problems that were not kept because more
	// than MaxResolved accumulated during one quiet window.
	ResolvedMore int
}

// MaxResolved bounds the resolved-problem buffer held during quiet hours.
const MaxResolved = 200

// Output is the result of one Update.
type Output struct {
	Events []Event
	Digest *Digest
}

type entry struct {
	title, detail string
	firstSeen     time.Time
	lastPushed    time.Time
	pushed        bool
}

// Tracker holds the per-key state.
type Tracker struct {
	p        Params
	entries  map[string]*entry
	resolved []Item
	overflow int // resolved items beyond MaxResolved, counted only
}

// New creates an empty tracker.
func New(p Params) *Tracker { return &Tracker{p: p, entries: map[string]*entry{}} }

// Active returns the number of currently open problems.
func (t *Tracker) Active() int { return len(t.entries) }

// Update advances the state machine with the findings of one cycle.
//
// apiDown freezes every key except check.KeyAPI: those are neither raised nor
// resolved, because their state is unknown. quiet says whether quiet hours are
// active right now.
func (t *Tracker) Update(now time.Time, findings []check.Finding, apiDown, quiet bool) Output {
	var out Output
	inScope := func(key string) bool { return !apiDown || key == check.KeyAPI }

	cur := make(map[string]check.Finding, len(findings))
	for _, f := range findings {
		if inScope(f.Key) {
			cur[f.Key] = f
		}
	}

	// Resolved problems.
	for _, key := range sortedKeys(t.entries) {
		if !inScope(key) {
			continue
		}
		if _, still := cur[key]; still {
			continue
		}
		e := t.entries[key]
		delete(t.entries, key)
		if e.pushed {
			out.Events = append(out.Events, Event{Kind: Recovery, Key: key, Title: e.title, Detail: e.detail, FirstSeen: e.firstSeen, Now: now})
		} else {
			if len(t.resolved) >= MaxResolved {
				t.overflow++
			} else {
				t.resolved = append(t.resolved, Item{Key: key, Title: e.title, Detail: e.detail, FirstSeen: e.firstSeen, ResolvedAt: now})
			}
		}
	}

	// New and ongoing problems.
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		f := cur[key]
		e, exists := t.entries[key]
		if !exists {
			e = &entry{firstSeen: now}
			t.entries[key] = e
		}
		e.title, e.detail = textutil.Clean(f.Title, textutil.MaxTitle), textutil.Clean(f.Detail, textutil.MaxTitle)
		age := now.Sub(e.firstSeen)
		escalated := !quiet || age >= t.p.EscalateAfter

		switch {
		case !e.pushed && !exists:
			if escalated {
				t.push(&out, Alert, key, e, now)
			}
		case !e.pushed:
			// Buffered earlier. Quiet: break through once old enough. Not quiet: the digest below takes it.
			if quiet && escalated {
				t.push(&out, Alert, key, e, now)
			}
		case t.p.RemindAfter > 0 && now.Sub(e.lastPushed) >= t.p.RemindAfter && escalated:
			t.push(&out, Reminder, key, e, now)
		}
	}

	// Quiet hours are over: flush the buffer as one digest.
	if !quiet {
		var d Digest
		for _, key := range sortedKeys(t.entries) {
			e := t.entries[key]
			if e.pushed {
				continue
			}
			d.Open = append(d.Open, Item{Key: key, Title: e.title, Detail: e.detail, FirstSeen: e.firstSeen})
			e.pushed, e.lastPushed = true, now
		}
		d.Resolved, t.resolved = t.resolved, nil
		d.ResolvedMore, t.overflow = t.overflow, 0
		if len(d.Open)+len(d.Resolved)+d.ResolvedMore > 0 {
			out.Digest = &d
		}
	}
	return out
}

func (t *Tracker) push(out *Output, k Kind, key string, e *entry, now time.Time) {
	e.pushed, e.lastPushed = true, now
	out.Events = append(out.Events, Event{Kind: k, Key: key, Title: e.title, Detail: e.detail, FirstSeen: e.firstSeen, Now: now})
}

func sortedKeys(m map[string]*entry) []string {
	k := make([]string, 0, len(m))
	for key := range m {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}
