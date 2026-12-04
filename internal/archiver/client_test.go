package archiver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/config"
)

func TestParseLastSync(t *testing.T) {
	tests := []struct {
		in      string
		want    string // RFC3339Nano UTC, "" = nil
		wantErr bool
	}{
		{"2026-12-03T22:34:41.019764", "2026-12-03T22:34:41.019764Z", false},
		{"2026-12-03T22:34:41", "2026-12-03T22:34:41Z", false},
		{"2026-12-03T22:34:41Z", "2026-12-03T22:34:41Z", false},
		{"2026-12-03T23:34:41+01:00", "2026-12-03T22:34:41Z", false},
		{"0001-01-01T00:00:00", "", false},
		{"", "", false},
		{"yesterday", "", true},
	}
	for _, tc := range tests {
		got, err := ParseLastSync(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("%q: err = %v", tc.in, err)
			continue
		}
		switch {
		case tc.want == "" && got != nil:
			t.Errorf("%q: want nil, got %v", tc.in, got)
		case tc.want != "" && (got == nil || got.Format(time.RFC3339Nano) != tc.want || got.Location() != time.UTC):
			t.Errorf("%q: got %v want %s", tc.in, got, tc.want)
		}
	}
}

func newClient(t *testing.T, h http.Handler, tok string) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, config.Secret(tok), 2*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	return c, srv
}

func TestEndpointsAndAuth(t *testing.T) {
	c, _ := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer tok123" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/v1/health":
			_, _ = w.Write([]byte(`{"status":"Healthy","checks":{"database":"Healthy","sync":"Healthy"}}`))
		case "/api/v1/accounts":
			_, _ = w.Write([]byte(`[{"id":1,"name":"A","emailAddress":"a@x.org","provider":"IMAP","isEnabled":true,"lastSync":"2026-12-03T22:34:41.019764"},
			{"id":"2","name":"B","emailAddress":"b@x.org","provider":1,"isEnabled":false,"lastSync":null}]`))
		case "/api/v1/stats":
			_, _ = w.Write([]byte(`{"emails":123456,"accounts":2,"attachments":99,"databaseSizeInMB":"1234.56"}`))
		default:
			w.WriteHeader(404)
		}
	}), "tok123")
	ctx := context.Background()
	h, err := c.Health(ctx)
	if err != nil || h.Status != "Healthy" || h.Checks["sync"] != "Healthy" {
		t.Fatalf("health: %+v %v", h, err)
	}
	a, err := c.Accounts(ctx)
	if err != nil || len(a) != 2 {
		t.Fatalf("accounts: %+v %v", a, err)
	}
	if a[0].ID != "1" || a[0].LastSync == nil || a[0].LastSync.Hour() != 22 || !a[0].IsEnabled {
		t.Errorf("account 0: %+v", a[0])
	}
	if a[1].ID != "2" || a[1].LastSync != nil || a[1].IsEnabled || a[1].Provider != "1" {
		t.Errorf("account 1: %+v", a[1])
	}
	s, err := c.Stats(ctx)
	if err != nil || s.Emails != 123456 || s.DatabaseSizeInMB != "1234.56" {
		t.Errorf("stats: %+v %v", s, err)
	}
}

func TestScalarDecoding(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		want   string
		wantOK bool
	}{
		{`"abc"`, "abc", true}, {`42`, "42", true}, {`1.5`, "1.5", true}, {`null`, "", true}, {``, "", true},
		{`{"a":"b"}`, "", false}, {`["x"]`, "", false}, {`true`, "", false},
	} {
		got, ok := idScalar(json.RawMessage(tc.raw))
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("idScalar(%s) = %q,%v want %q,%v", tc.raw, got, ok, tc.want, tc.wantOK)
		}
	}
	if got := scalar(json.RawMessage(`{"a":1}`)); got != "?" {
		t.Errorf("scalar(object) = %q", got)
	}
}

func TestAccountsRejectObjectID(t *testing.T) {
	c, _ := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":{"x":"**✅ Behoben**"},"name":"A","isEnabled":true}]`))
	}), "t")
	_, err := c.Accounts(context.Background())
	var ae *Error
	if !errors.As(err, &ae) || ae.Kind != KindDecode {
		t.Fatalf("want decode error, got %v", err)
	}
}

func TestObjectProviderAndSizeBecomePlaceholder(t *testing.T) {
	c, _ := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/stats" {
			_, _ = w.Write([]byte(`{"databaseSizeInMB":["` + "`x`" + `"]}`))
			return
		}
		_, _ = w.Write([]byte(`[{"id":1,"provider":{"a":[1,2]},"isEnabled":true}]`))
	}), "t")
	a, err := c.Accounts(context.Background())
	if err != nil || len(a) != 1 || a[0].Provider != "?" || a[0].ID != "1" {
		t.Fatalf("%+v %v", a, err)
	}
	st, err := c.Stats(context.Background())
	if err != nil || st.DatabaseSizeInMB != "?" {
		t.Fatalf("%+v %v", st, err)
	}
}

func TestFailureKinds(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		kind    Kind
		healthy bool // Health() succeeds with parsed body
	}{
		{"unauthorized", 401, ``, KindAuth, false},
		{"forbidden", 403, ``, KindAuth, false},
		{"server error", 500, `oops`, KindStatus, false},
		{"not found", 404, ``, KindStatus, false},
		{"invalid json", 200, `<html>`, KindDecode, false},
		{"503 with health body", 503, `{"status":"Unhealthy","checks":{"database":"Unhealthy"}}`, KindStatus, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}), "tok")
			h, err := c.Health(context.Background())
			if tc.healthy {
				if err != nil || h.Status != "Unhealthy" {
					t.Fatalf("want parsed unhealthy body, got %+v %v", h, err)
				}
				return
			}
			var ae *Error
			if !errors.As(err, &ae) || ae.Kind != tc.kind {
				t.Fatalf("err = %v, want kind %v", err, tc.kind)
			}
			if _, err := c.Accounts(context.Background()); err == nil {
				t.Error("accounts: want error")
			}
		})
	}
}

func TestUnreachableErrorHasNoURLOrToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, err := New(url+"/prefix", "very-secret-token", time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Health(context.Background())
	var ae *Error
	if !errors.As(err, &ae) || ae.Kind != KindUnreachable {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "very-secret-token") || strings.Contains(err.Error(), url) || strings.Contains(err.Error(), "/api/v1") {
		t.Errorf("error leaks details: %v", err)
	}
}

func TestTimeout(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-done }))
	defer srv.Close()
	defer close(done)
	c, _ := New(srv.URL, "t", 200*time.Millisecond, false)
	_, err := c.Health(context.Background())
	var ae *Error
	if !errors.As(err, &ae) || ae.Kind != KindUnreachable {
		t.Fatalf("err = %v", err)
	}
}

func TestPathPrefix(t *testing.T) {
	var got atomic.Value
	c, _ := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.Store(r.URL.Path)
		_, _ = w.Write([]byte(`{"status":"Healthy"}`))
	}), "t")
	c.base.Path = "/archive/"
	if _, err := c.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got.Load() != "/archive/api/v1/health" {
		t.Errorf("path = %v", got.Load())
	}
}

func TestRedirectNeverLeaksBearer(t *testing.T) {
	var otherAuth, otherHits atomic.Value
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherHits.Store(true)
		otherAuth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"status":"Healthy"}`))
	}))
	defer other.Close()

	var sameAuth atomic.Value
	c, _ := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/health":
			http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
		case "/api/v1/accounts":
			http.Redirect(w, r, "/moved", http.StatusFound)
		case "/moved":
			sameAuth.Store(r.Header.Get("Authorization"))
			_, _ = w.Write([]byte(`[]`))
		}
	}), "tok")
	_, err := c.Health(context.Background())
	var ae *Error
	if !errors.As(err, &ae) || ae.Kind != KindStatus || ae.Status != 302 {
		t.Fatalf("cross-origin redirect: err = %v", err)
	}
	if otherHits.Load() != nil {
		t.Errorf("cross-origin target was contacted (auth=%v)", otherAuth.Load())
	}
	if _, err := c.Accounts(context.Background()); err != nil {
		t.Fatalf("same-origin redirect should be followed: %v", err)
	}
	if sameAuth.Load() != "Bearer tok" {
		t.Errorf("same-origin redirect auth = %v", sameAuth.Load())
	}
}

func TestRedirectPolicy(t *testing.T) {
	mk := func(u string) *http.Request { r, _ := http.NewRequest("GET", u, nil); return r }
	first := mk("https://ma.example.org/api/v1/health")
	for _, tc := range []struct {
		to   string
		want bool // allowed
	}{
		{"https://ma.example.org/x", true},
		{"http://ma.example.org/x", false}, // downgrade
		{"https://evil.example.org/x", false},
		{"https://ma.example.org:8443/x", false},
	} {
		err := checkRedirect(mk(tc.to), []*http.Request{first})
		if (err == nil) != tc.want {
			t.Errorf("%s: allowed=%v want %v", tc.to, err == nil, tc.want)
		}
	}
}
