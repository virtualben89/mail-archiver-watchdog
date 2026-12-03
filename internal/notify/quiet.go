// Package notify delivers messages to Gotify: formatting, quiet hours and a
// bounded in-memory outbox that is retried on the next cycle.
package notify

import "time"

// Quiet is a daily quiet-hours window in a time zone. The window is compared on
// the wall clock of that zone, so it follows DST changes automatically: 22:00-06:00
// always means 22:00 to 06:00 local time, whatever the UTC offset is that day.
type Quiet struct {
	start, end int // minutes since local midnight
	loc        *time.Location
}

// NewQuiet creates a window from minutes since midnight. start > end spans midnight.
func NewQuiet(start, end int, loc *time.Location) *Quiet {
	if loc == nil {
		loc = time.UTC
	}
	return &Quiet{start: start, end: end, loc: loc}
}

// Active reports whether now lies inside the window. A nil Quiet is never active.
func (q *Quiet) Active(now time.Time) bool {
	if q == nil {
		return false
	}
	l := now.In(q.loc)
	m := l.Hour()*60 + l.Minute()
	if q.start < q.end {
		return m >= q.start && m < q.end
	}
	return m >= q.start || m < q.end
}
