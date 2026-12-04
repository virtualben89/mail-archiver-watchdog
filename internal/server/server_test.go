package server

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestHealthz(t *testing.T) {
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	hb := NewHeartbeat(t0)
	cur := t0
	h := Handler(hb, 5*time.Minute, func() time.Time { return cur })
	get := func(method, path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec.Code
	}
	if c := get("GET", "/healthz"); c != 200 {
		t.Errorf("fresh = %d", c)
	}
	cur = t0.Add(9*time.Minute + 59*time.Second)
	if c := get("GET", "/healthz"); c != 200 {
		t.Errorf("just under 2x = %d", c)
	}
	cur = t0.Add(10 * time.Minute)
	if c := get("GET", "/healthz"); c != 503 {
		t.Errorf("2x = %d", c)
	}
	hb.Beat(cur)
	if c := get("GET", "/healthz"); c != 200 {
		t.Errorf("after beat = %d", c)
	}
	if c := get("GET", "/other"); c != 404 {
		t.Errorf("other path = %d", c)
	}
	if c := get("POST", "/healthz"); c != 405 {
		t.Errorf("POST = %d", c)
	}
}
