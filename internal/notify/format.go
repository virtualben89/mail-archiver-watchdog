package notify

import (
	"fmt"
	"strings"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/state"
)

// Priorities maps message classes to Gotify priorities.
type Priorities struct {
	Alert, Recovery, Digest int
}

// Formatter renders state output as Gotify messages (German, markdown).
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

// Event renders one immediate notification.
func (f Formatter) Event(e state.Event) Message {
	age := dur(e.Now.Sub(e.FirstSeen))
	switch e.Kind {
	case state.Recovery:
		return Message{
			Title:    "✅ Behoben: " + e.Title,
			Body:     fmt.Sprintf("**%s**\n\n%s\n\nDas Problem bestand %s (seit %s) und ist behoben.", e.Title, e.Detail, age, f.ts(e.FirstSeen)),
			Priority: f.Prio.Recovery,
		}
	case state.Reminder:
		return Message{
			Title:    "⏰ Erinnerung: " + e.Title,
			Body:     fmt.Sprintf("**%s**\n\n%s\n\nBesteht seit %s (%s).", e.Title, e.Detail, f.ts(e.FirstSeen), age),
			Priority: f.Prio.Alert,
		}
	default:
		return Message{
			Title:    "🚨 " + e.Title,
			Body:     fmt.Sprintf("**%s**\n\n%s\n\nErkannt: %s", e.Title, e.Detail, f.ts(e.FirstSeen)),
			Priority: f.Prio.Alert,
		}
	}
}

// Digest renders the collected buffer as one message.
func (f Formatter) Digest(d state.Digest, now time.Time) Message {
	var b strings.Builder
	if len(d.Open) > 0 {
		b.WriteString("**Noch offen**\n\n")
		for _, it := range d.Open {
			fmt.Fprintf(&b, "- %s (seit %s): %s\n", it.Title, f.ts(it.FirstSeen), it.Detail)
		}
	}
	if len(d.Resolved) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Zwischenzeitlich behoben**\n\n")
		for _, it := range d.Resolved {
			fmt.Fprintf(&b, "- war: %s (behoben, %s bis %s)\n", it.Title, f.ts(it.FirstSeen), f.ts(it.ResolvedAt))
		}
	}
	title := "📋 Mail-Archiver: Sammelmeldung der Ruhezeit"
	if len(d.Open) == 0 {
		title += " (alles behoben)"
	}
	return Message{Title: title, Body: strings.TrimRight(b.String(), "\n"), Priority: f.Prio.Digest}
}
