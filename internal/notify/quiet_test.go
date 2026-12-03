package notify

import (
	"testing"
	"time"
)

func berlin(t *testing.T) *time.Location {
	t.Helper()
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestQuietAcrossMidnight(t *testing.T) {
	loc := berlin(t)
	q := NewQuiet(22*60, 6*60, loc)
	for _, tc := range []struct {
		h, m int
		want bool
	}{
		{21, 59, false}, {22, 0, true}, {23, 30, true}, {0, 0, true}, {3, 15, true},
		{5, 59, true}, {6, 0, false}, {12, 0, false},
	} {
		now := time.Date(2026, 12, 3, tc.h, tc.m, 0, 0, loc)
		if got := q.Active(now); got != tc.want {
			t.Errorf("%02d:%02d = %v, want %v", tc.h, tc.m, got, tc.want)
		}
	}
}

func TestQuietSameDayWindow(t *testing.T) {
	loc := berlin(t)
	q := NewQuiet(13*60, 15*60, loc)
	for h, want := range map[int]bool{12: false, 13: true, 14: true, 15: false} {
		if got := q.Active(time.Date(2026, 12, 3, h, 0, 0, 0, loc)); got != want {
			t.Errorf("%d:00 = %v, want %v", h, got, want)
		}
	}
}

func TestQuietUsesConfiguredZoneNotUTC(t *testing.T) {
	loc := berlin(t)
	q := NewQuiet(22*60, 6*60, loc)
	// 21:30 UTC in winter is 22:30 Berlin: quiet. In summer (UTC+2) it is 23:30: quiet too;
	// 20:30 UTC is 21:30 Berlin in winter (not quiet) but 22:30 in summer (quiet).
	if !q.Active(time.Date(2026, 12, 3, 21, 30, 0, 0, time.UTC)) {
		t.Error("winter 21:30 UTC should be quiet")
	}
	if q.Active(time.Date(2026, 12, 3, 20, 30, 0, 0, time.UTC)) {
		t.Error("winter 20:30 UTC (21:30 CET) must not be quiet")
	}
	if !q.Active(time.Date(2026, 7, 3, 20, 30, 0, 0, time.UTC)) {
		t.Error("summer 20:30 UTC (22:30 CEST) should be quiet")
	}
	if q.Active(time.Date(2026, 7, 3, 4, 30, 0, 0, time.UTC)) {
		t.Error("summer 04:30 UTC (06:30 CEST) must not be quiet")
	}
	if !q.Active(time.Date(2026, 12, 3, 4, 30, 0, 0, time.UTC)) {
		t.Error("winter 04:30 UTC (05:30 CET) should be quiet")
	}
}

func TestQuietDSTSpringForward(t *testing.T) {
	// 2026-03-29: Berlin jumps 02:00 CET -> 03:00 CEST. The night window 22:00-06:00 must end at 06:00 local
	// (04:00 UTC), one UTC hour earlier than the day before.
	loc := berlin(t)
	q := NewQuiet(22*60, 6*60, loc)
	if !q.Active(time.Date(2026, 3, 29, 3, 59, 0, 0, time.UTC)) { // 05:59 CEST
		t.Error("05:59 CEST should be quiet")
	}
	if q.Active(time.Date(2026, 3, 29, 4, 0, 0, 0, time.UTC)) { // 06:00 CEST
		t.Error("06:00 CEST must end the window")
	}
	if q.Active(time.Date(2026, 3, 28, 5, 30, 0, 0, time.UTC)) {
		t.Error("06:30 CET on 28th must not be quiet")
	}
	// Window straddling the gap: 01:30-03:30 local. 01:59 CET and 03:00 CEST (UTC 01:00) are both inside.
	g := NewQuiet(90, 210, loc)
	if !g.Active(time.Date(2026, 3, 29, 0, 59, 0, 0, time.UTC)) || !g.Active(time.Date(2026, 3, 29, 1, 0, 0, 0, time.UTC)) {
		t.Error("window across the spring gap should be continuously active")
	}
	if g.Active(time.Date(2026, 3, 29, 1, 30, 0, 0, time.UTC)) { // 03:30 CEST
		t.Error("03:30 CEST must be outside")
	}
}

func TestQuietDSTFallBack(t *testing.T) {
	// 2026-10-25: 03:00 CEST -> 02:00 CET, the hour 02:00-03:00 happens twice.
	loc := berlin(t)
	q := NewQuiet(22*60, 6*60, loc)
	first := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)  // 02:30 CEST
	second := time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC) // 02:30 CET
	if !q.Active(first) || !q.Active(second) {
		t.Error("both 02:30 occurrences are inside the night window")
	}
	if !q.Active(time.Date(2026, 10, 25, 4, 59, 0, 0, time.UTC)) { // 05:59 CET
		t.Error("05:59 CET should be quiet")
	}
	if q.Active(time.Date(2026, 10, 25, 5, 0, 0, 0, time.UTC)) { // 06:00 CET
		t.Error("06:00 CET ends the window")
	}
	// Window 02:30-02:45 local is hit twice on that day (once per offset).
	w := NewQuiet(150, 165, loc)
	if !w.Active(time.Date(2026, 10, 25, 0, 40, 0, 0, time.UTC)) || !w.Active(time.Date(2026, 10, 25, 1, 40, 0, 0, time.UTC)) {
		t.Error("repeated hour should match twice")
	}
}

func TestNilQuiet(t *testing.T) {
	var q *Quiet
	if q.Active(time.Now()) {
		t.Error("nil quiet must be inactive")
	}
}
