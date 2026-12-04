package config

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string, files map[string]string) Env {
	return Env{
		Getenv: func(k string) string { return m[k] },
		ReadFile: func(p string) ([]byte, error) {
			if c, ok := files[p]; ok {
				return []byte(c), nil
			}
			return nil, errors.New("no such file")
		},
	}
}

func minimal() map[string]string {
	return map[string]string{
		"MA_BASE_URL":  "https://ma.example.org/",
		"MA_API_TOKEN": "ma-secret-token",
		"GOTIFY_URL":   "http://gotify:80",
		"GOTIFY_TOKEN": "gotify-secret-token",
	}
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(minimal(), nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "https://ma.example.org" {
		t.Errorf("BaseURL = %q", c.BaseURL)
	}
	if c.CheckInterval != 5*time.Minute || c.StaleAfter != 45*time.Minute || c.RemindAfter != 0 ||
		c.QuietEscalateAfter != time.Hour || c.HTTPTimeout != 15*time.Second {
		t.Errorf("duration defaults wrong: %+v", c)
	}
	if c.PrioAlert != 8 || c.PrioRecovery != 4 || c.PrioDigest != 5 {
		t.Errorf("priority defaults wrong")
	}
	if c.ExpectedAccounts != -1 || c.QuietEnabled() || c.Location != time.UTC || c.Listen != "" {
		t.Errorf("defaults wrong: %+v", c)
	}
	if c.LogFormat != "text" || c.LogLevel != slog.LevelInfo {
		t.Errorf("log defaults wrong")
	}
}

func TestFileVariants(t *testing.T) {
	m := minimal()
	delete(m, "MA_API_TOKEN")
	delete(m, "GOTIFY_TOKEN")
	m["MA_API_TOKEN_FILE"] = "/run/secrets/ma"
	m["GOTIFY_TOKEN_FILE"] = "/run/secrets/g"
	c, err := Load(env(m, map[string]string{"/run/secrets/ma": "from-file\n", "/run/secrets/g": " g-file \r\n"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.APIToken.Reveal() != "from-file" || c.GotifyToken.Reveal() != "g-file" {
		t.Errorf("file tokens not trimmed/read")
	}
}

func TestOptions(t *testing.T) {
	m := minimal()
	m["TZ"] = "Europe/Berlin"
	m["QUIET_HOURS"] = "22:00-06:00"
	m["EXPECTED_ACCOUNTS"] = "7"
	m["IGNORE_ACCOUNTS"] = " A@x.org, ,b@X.org "
	m["REMIND_AFTER"] = "2h"
	m["NOTIFY_ON_START"] = "true"
	m["LOG_LEVEL"] = "DEBUG"
	m["LOG_FORMAT"] = "json"
	m["LISTEN_ADDR"] = ":8080"
	c, err := Load(env(m, nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.QuietStart != 22*60 || c.QuietEnd != 6*60 || c.Location.String() != "Europe/Berlin" {
		t.Errorf("quiet/tz wrong: %+v", c)
	}
	if c.ExpectedAccounts != 7 || !c.IgnoreAccounts["a@x.org"] || !c.IgnoreAccounts["b@x.org"] || len(c.IgnoreAccounts) != 2 {
		t.Errorf("accounts wrong: %v", c.IgnoreAccounts)
	}
	if c.RemindAfter != 2*time.Hour || !c.NotifyOnStart || c.LogLevel != slog.LevelDebug || c.LogFormat != "json" || c.Listen != ":8080" {
		t.Errorf("options wrong")
	}
}

func TestValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		mut  func(map[string]string)
		want string
	}{
		{"no base url", func(m map[string]string) { delete(m, "MA_BASE_URL") }, "MA_BASE_URL is required"},
		{"bad scheme", func(m map[string]string) { m["MA_BASE_URL"] = "ftp://x" }, "MA_BASE_URL must be an http(s) URL"},
		{"userinfo", func(m map[string]string) { m["GOTIFY_URL"] = "http://u:p@x" }, "must not contain credentials"},
		{"query", func(m map[string]string) { m["GOTIFY_URL"] = "http://x/?a=b" }, "query or fragment"},
		{"no token", func(m map[string]string) { delete(m, "MA_API_TOKEN") }, "MA_API_TOKEN or MA_API_TOKEN_FILE is required"},
		{"both token", func(m map[string]string) { m["GOTIFY_TOKEN_FILE"] = "/x" }, "only one of GOTIFY_TOKEN"},
		{"missing file", func(m map[string]string) { delete(m, "MA_API_TOKEN"); m["MA_API_TOKEN_FILE"] = "/nope" }, "MA_API_TOKEN_FILE: cannot read"},
		{"token with space", func(m map[string]string) { m["MA_API_TOKEN"] = "a b" }, "whitespace"},
		{"bad duration", func(m map[string]string) { m["CHECK_INTERVAL"] = "five" }, "CHECK_INTERVAL"},
		{"zero interval", func(m map[string]string) { m["CHECK_INTERVAL"] = "0s" }, "below the minimum"},
		{"negative stale", func(m map[string]string) { m["STALE_AFTER"] = "-5m" }, "STALE_AFTER"},
		{"bad tz", func(m map[string]string) { m["TZ"] = "Mars/Base" }, "TZ: unknown"},
		{"bad quiet", func(m map[string]string) { m["QUIET_HOURS"] = "22-06" }, "QUIET_HOURS"},
		{"quiet 25h", func(m map[string]string) { m["QUIET_HOURS"] = "25:00-06:00" }, "QUIET_HOURS"},
		{"quiet empty window", func(m map[string]string) { m["QUIET_HOURS"] = "10:00-10:00" }, "must differ"},
		{"bad expected", func(m map[string]string) { m["EXPECTED_ACCOUNTS"] = "-1" }, "EXPECTED_ACCOUNTS"},
		{"bad bool", func(m map[string]string) { m["TLS_INSECURE_SKIP_VERIFY"] = "maybe" }, "TLS_INSECURE_SKIP_VERIFY"},
		{"bad prio", func(m map[string]string) { m["PRIORITY_ALERT"] = "11" }, "PRIORITY_ALERT"},
		{"bad level", func(m map[string]string) { m["LOG_LEVEL"] = "loud" }, "LOG_LEVEL"},
		{"bad format", func(m map[string]string) { m["LOG_FORMAT"] = "xml" }, "LOG_FORMAT"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := minimal()
			tc.mut(m)
			_, err := Load(env(m, nil))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestAllErrorsReportedAtOnce(t *testing.T) {
	_, err := Load(env(map[string]string{}, nil))
	if err == nil {
		t.Fatal("want error")
	}
	for _, w := range []string{"MA_BASE_URL", "MA_API_TOKEN", "GOTIFY_URL", "GOTIFY_TOKEN"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("missing %s in %v", w, err)
		}
	}
}

func TestSecretNeverFormatted(t *testing.T) {
	s := Secret("super-secret-value")
	var buf bytes.Buffer
	lg := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	lg.Debug("x", "tok", s, slog.Any("cfg", struct{ T Secret }{s}))
	c, _ := Load(env(minimal(), nil))
	lg.Debug("cfg", "cfg", c)
	out := buf.String() + fmt.Sprintf("%v %s %+v %#v %q", s, s, s, s, s) + fmt.Sprint(c.APIToken, c.GotifyToken)
	for _, secret := range []string{"super-secret-value", "ma-secret-token", "gotify-secret-token"} {
		if strings.Contains(out, secret) {
			t.Errorf("secret %q leaked: %s", secret, out)
		}
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Error("expected redaction marker")
	}
}

func TestStartupGrace(t *testing.T) {
	c, err := Load(env(minimal(), nil))
	if err != nil || c.StartupGrace != 60*time.Second {
		t.Fatalf("default = %v, %v", c.StartupGrace, err)
	}
	for in, want := range map[string]time.Duration{"0": 0, "0s": 0, "5s": 5 * time.Second, "10m": 10 * time.Minute} {
		m := minimal()
		m["STARTUP_GRACE"] = in
		c, err := Load(env(m, nil))
		if err != nil || c.StartupGrace != want {
			t.Errorf("STARTUP_GRACE=%q = %v, %v; want %v", in, c.StartupGrace, err, want)
		}
	}
	for _, in := range []string{"-5s", "11m", "1h", "soon", "10"} {
		m := minimal()
		m["STARTUP_GRACE"] = in
		if _, err := Load(env(m, nil)); err == nil || !strings.Contains(err.Error(), "STARTUP_GRACE") {
			t.Errorf("STARTUP_GRACE=%q: err = %v", in, err)
		}
	}
}

func TestStartupGraceInLogValue(t *testing.T) {
	c, err := Load(env(minimal(), nil))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "config", c)
	if !strings.Contains(buf.String(), "startup_grace=1m0s") {
		t.Errorf("log: %s", buf.String())
	}
}
