// Package server exposes the optional liveness endpoint.
package server

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

// Heartbeat records when the check loop last completed a cycle.
type Heartbeat struct{ last atomic.Int64 }

// NewHeartbeat starts the heartbeat at t, so a fresh process counts as alive
// until it has missed two intervals.
func NewHeartbeat(t time.Time) *Heartbeat {
	h := &Heartbeat{}
	h.Beat(t)
	return h
}

// Beat marks a completed cycle.
func (h *Heartbeat) Beat(t time.Time) { h.last.Store(t.UnixNano()) }

// Last returns the time of the last completed cycle.
func (h *Heartbeat) Last() time.Time { return time.Unix(0, h.last.Load()) }

// Handler serves /healthz: liveness only. 200 if the last completed check loop
// is younger than 2x interval, else 503. It says nothing about whether the
// monitored system is healthy; that is what the notifications are for.
func Handler(hb *Heartbeat, interval time.Duration, now func() time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		age := now().Sub(hb.Last())
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if age < 2*interval {
			_, _ = fmt.Fprintln(w, "ok")
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = fmt.Fprintf(w, "stale: last check loop %s ago\n", age.Round(time.Second))
	})
	return mux
}

// New wraps a handler in an http.Server with conservative timeouts.
func New(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
}
