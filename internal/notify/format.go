package notify

import (
	"fmt"
	"strings"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/state"
	"github.com/virtualben89/mail-archiver-watchdog/internal/textutil"
)

// Priorities maps message classes to Gotify priorities.
type Priorities struct {
	Alert, Recovery, Digest int
}

// MaxListItems bounds how many items a digest or aggregated message lists
// before it falls back to "and N more".
const MaxListItems = 100

// Formatter renders state output as Gotify messages (German, markdown).
//
// Everything that originates from the API goes through textutil: titles are
// single-line plain text, body values are cleaned and markdown-escaped, so a
// hostile account name cannot add lines, links, images or fake status lines.
type Formatter struct {
	Prio Priorities
	Loc  *time.Location
}

func (f Formatter) ts(t time.Time) string {
	return t.In(f.Loc).Format("02.01.2006 15:04")
}

func dur(d time.Duration) string {
	if d < time.Minute {
		return "unter 1 Min."
	}
	d = d.Round(time.Minute)
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h >= 48:
		return fmt.Sprintf("%d Tage %d Std.", h/24, h%24)
	case h > 0:
		return fmt.Sprintf("%d Std. %d Min.", h, m)
	}
	return fmt.Sprintf("%d Min.", m)
}

// title builds a single-line plain-text title.
func title(prefix, s string) string { return textutil.Clean(prefix+s, textutil.MaxTitle) }

// body caps a finished body.
func body(s string) string { return textutil.TruncateBytes(s, textutil.MaxBody) }

func esc(s string) string { return textutil.Text(s, textutil.MaxTitle) }

// Event renders one immediate notification.
func (f Formatter) Event(e state.Event) Message {
	age := dur(e.Now.Sub(e.FirstSeen))
	t, d := esc(e.Title), esc(e.Detail)
	switch e.Kind {
	case state.Recovery:
		return Message{
			Title:    title("✅ Behoben: ", e.Title),
			Body:     body(fmt.Sprintf("**%s**\n\n%s\n\nDas Problem bestand %s (seit %s) und ist behoben.", t, d, age, f.ts(e.FirstSeen))),
			Priority: f.Prio.Recovery,
		}
	case state.Reminder:
		return Message{
			Title:    title("⏰ Erinnerung: ", e.Title),
			Body:     body(fmt.Sprintf("**%s**\n\n%s\n\nBesteht seit %s (%s).", t, d, f.ts(e.FirstSeen), age)),
			Priority: f.Prio.Alert,
		}
	default:
		return Message{
			Title:    title("🚨 ", e.Title),
			Body:     body(fmt.Sprintf("**%s**\n\n%s\n\nErkannt: %s", t, d, f.ts(e.FirstSeen))),
			Priority: f.Prio.Alert,
		}
	}
}

// Aggregate renders many events of one cycle as a single message, so a mass
// failure (for example all accounts stale at once) neither floods Gotify nor
// overflows the outbox. Every event is listed by title, up to MaxListItems
// per section.
func (f Formatter) Aggregate(events []state.Event) Message {
	var b strings.Builder
	prio := f.Prio.Recovery
	sections := []struct {
		head string
		kind state.Kind
	}{
		{"Neue Probleme", state.Alert},
		{"Erinnerungen", state.Reminder},
		{"Behoben", state.Recovery},
	}
	for _, s := range sections {
		var items []state.Event
		for _, e := range events {
			if e.Kind == s.kind {
				items = append(items, e)
			}
		}
		if len(items) == 0 {
			continue
		}
		if s.kind != state.Recovery && f.Prio.Alert > prio {
			prio = f.Prio.Alert
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "**%s (%d)**\n\n", s.head, len(items))
		for i, e := range items {
			if i == MaxListItems {
				fmt.Fprintf(&b, "- … und %d weitere\n", len(items)-MaxListItems)
				break
			}
			fmt.Fprintf(&b, "- %s (seit %s)\n", esc(e.Title), f.ts(e.FirstSeen))
		}
	}
	return Message{
		Title:    title("🚨 ", fmt.Sprintf("Mail-Archiver: %d Meldungen gleichzeitig", len(events))),
		Body:     body(strings.TrimRight(b.String(), "\n")),
		Priority: prio,
	}
}

// Digest renders the collected buffer as one message.
func (f Formatter) Digest(d state.Digest, now time.Time) Message {
	var b strings.Builder
	if len(d.Open) > 0 {
		b.WriteString("**Noch offen**\n\n")
		for i, it := range d.Open {
			if i == MaxListItems {
				fmt.Fprintf(&b, "- … und %d weitere\n", len(d.Open)-MaxListItems)
				break
			}
			fmt.Fprintf(&b, "- %s (seit %s): %s\n", esc(it.Title), f.ts(it.FirstSeen), esc(it.Detail))
		}
	}
	if len(d.Resolved) > 0 || d.ResolvedMore > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Zwischenzeitlich behoben**\n\n")
		for i, it := range d.Resolved {
			if i == MaxListItems {
				fmt.Fprintf(&b, "- … und %d weitere\n", len(d.Resolved)-MaxListItems+d.ResolvedMore)
				break
			}
			fmt.Fprintf(&b, "- war: %s (behoben, %s bis %s)\n", esc(it.Title), f.ts(it.FirstSeen), f.ts(it.ResolvedAt))
		}
		if len(d.Resolved) <= MaxListItems && d.ResolvedMore > 0 {
			fmt.Fprintf(&b, "- … und %d weitere\n", d.ResolvedMore)
		}
	}
	t := "📋 Mail-Archiver: Sammelmeldung der Ruhezeit"
	if len(d.Open) == 0 {
		t += " (alles behoben)"
	}
	return Message{Title: t, Body: body(strings.TrimRight(b.String(), "\n")), Priority: f.Prio.Digest}
}
