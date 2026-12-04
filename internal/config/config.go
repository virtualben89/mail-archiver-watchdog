// Package config loads and validates the watchdog configuration from the
// environment. There is no config file.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// MaxStartupGrace bounds STARTUP_GRACE: a longer wait would hide a real outage.
const MaxStartupGrace = 10 * time.Minute

// Config is the validated runtime configuration.
type Config struct {
	BaseURL  string // Mail-Archiver base URL
	APIToken Secret

	GotifyURL   string
	GotifyToken Secret

	CheckInterval      time.Duration
	StaleAfter         time.Duration
	RemindAfter        time.Duration // 0 = off
	QuietHours         string        // raw, empty = off
	QuietStart         int           // minutes since midnight
	QuietEnd           int           // minutes since midnight
	QuietEscalateAfter time.Duration
	Location           *time.Location

	ExpectedAccounts int // -1 = not set
	IgnoreAccounts   map[string]bool

	StartupGrace  time.Duration // 0 = off
	HTTPTimeout   time.Duration
	InsecureTLS   bool
	PrioAlert     int
	PrioRecovery  int
	PrioDigest    int
	NotifyOnStart bool

	LogLevel  slog.Level
	LogFormat string // text or json
	Listen    string // empty = no HTTP server
}

// QuietEnabled reports whether quiet hours are configured.
func (c *Config) QuietEnabled() bool { return c.QuietHours != "" }

// LogValue lists the non-secret settings; tokens stay redacted.
func (c *Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("ma_base_url", c.BaseURL),
		slog.Any("ma_api_token", c.APIToken),
		slog.String("gotify_url", c.GotifyURL),
		slog.Any("gotify_token", c.GotifyToken),
		slog.Duration("check_interval", c.CheckInterval),
		slog.Duration("stale_after", c.StaleAfter),
		slog.Duration("remind_after", c.RemindAfter),
		slog.String("quiet_hours", c.QuietHours),
		slog.Duration("quiet_escalate_after", c.QuietEscalateAfter),
		slog.String("tz", c.Location.String()),
		slog.Int("expected_accounts", c.ExpectedAccounts),
		slog.Int("ignore_accounts", len(c.IgnoreAccounts)),
		slog.Duration("startup_grace", c.StartupGrace),
		slog.Duration("http_timeout", c.HTTPTimeout),
		slog.Bool("tls_insecure_skip_verify", c.InsecureTLS),
		slog.Int("priority_alert", c.PrioAlert),
		slog.Int("priority_recovery", c.PrioRecovery),
		slog.Int("priority_digest", c.PrioDigest),
		slog.Bool("notify_on_start", c.NotifyOnStart),
		slog.String("listen_addr", c.Listen),
	)
}

// Env abstracts the process environment and file reads for tests.
type Env struct {
	Getenv   func(string) string
	ReadFile func(string) ([]byte, error)
}

// OSEnv reads from the real process environment.
func OSEnv() Env { return Env{Getenv: os.Getenv, ReadFile: os.ReadFile} }

// Load reads, defaults and validates the configuration. All problems are
// reported at once, joined into a single error.
func Load(e Env) (*Config, error) {
	l := &loader{env: e}
	c := &Config{ExpectedAccounts: -1, IgnoreAccounts: map[string]bool{}}

	c.BaseURL = l.url("MA_BASE_URL")
	c.APIToken = l.secret("MA_API_TOKEN")
	c.GotifyURL = l.url("GOTIFY_URL")
	c.GotifyToken = l.secret("GOTIFY_TOKEN")

	c.CheckInterval = l.duration("CHECK_INTERVAL", 5*time.Minute, time.Second, false)
	c.StaleAfter = l.duration("STALE_AFTER", 45*time.Minute, time.Second, false)
	c.RemindAfter = l.duration("REMIND_AFTER", 0, 0, true)
	c.QuietEscalateAfter = l.duration("QUIET_ESCALATE_AFTER", 60*time.Minute, 0, true)
	c.StartupGrace = l.duration("STARTUP_GRACE", 60*time.Second, 0, true)
	if c.StartupGrace > MaxStartupGrace {
		l.fail("STARTUP_GRACE: %s is above the maximum %s", c.StartupGrace, MaxStartupGrace)
		c.StartupGrace = 60 * time.Second
	}
	c.HTTPTimeout = l.duration("HTTP_TIMEOUT", 15*time.Second, time.Second, false)

	tz := l.get("TZ")
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		l.fail("TZ: unknown time zone %q", tz)
		loc = time.UTC
	}
	c.Location = loc

	c.QuietHours = l.get("QUIET_HOURS")
	if c.QuietHours != "" {
		var perr error
		c.QuietStart, c.QuietEnd, perr = ParseQuietHours(c.QuietHours)
		if perr != nil {
			l.fail("QUIET_HOURS: %v", perr)
		}
	}

	if v := l.get("EXPECTED_ACCOUNTS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			l.fail("EXPECTED_ACCOUNTS: %q is not a non-negative integer", v)
		} else {
			c.ExpectedAccounts = n
		}
	}
	for _, a := range strings.Split(l.get("IGNORE_ACCOUNTS"), ",") {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
			c.IgnoreAccounts[a] = true
		}
	}

	c.InsecureTLS = l.boolean("TLS_INSECURE_SKIP_VERIFY", false)
	c.NotifyOnStart = l.boolean("NOTIFY_ON_START", false)
	c.PrioAlert = l.priority("PRIORITY_ALERT", 8)
	c.PrioRecovery = l.priority("PRIORITY_RECOVERY", 4)
	c.PrioDigest = l.priority("PRIORITY_DIGEST", 5)

	switch lv := strings.ToLower(l.getDefault("LOG_LEVEL", "info")); lv {
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "info":
		c.LogLevel = slog.LevelInfo
	case "warn", "warning":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		l.fail("LOG_LEVEL: %q is not one of debug, info, warn, error", lv)
	}
	switch f := strings.ToLower(l.getDefault("LOG_FORMAT", "text")); f {
	case "text", "json":
		c.LogFormat = f
	default:
		l.fail("LOG_FORMAT: %q is not one of text, json", f)
	}
	c.Listen = l.get("LISTEN_ADDR")

	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	return c, nil
}

// ParseQuietHours parses "HH:MM-HH:MM" into minutes since midnight.
func ParseQuietHours(s string) (start, end int, err error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, fmt.Errorf("%q: expected HH:MM-HH:MM", s)
	}
	if start, err = parseClock(a); err != nil {
		return 0, 0, fmt.Errorf("%q: %w", s, err)
	}
	if end, err = parseClock(b); err != nil {
		return 0, 0, fmt.Errorf("%q: %w", s, err)
	}
	if start == end {
		return 0, 0, fmt.Errorf("%q: start and end must differ", s)
	}
	return start, end, nil
}

func parseClock(s string) (int, error) {
	s = strings.TrimSpace(s)
	t, err := time.Parse("15:04", s)
	if err != nil {
		return 0, fmt.Errorf("invalid time %q (want HH:MM)", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

type loader struct {
	env  Env
	errs []error
}

func (l *loader) fail(format string, a ...any) { l.errs = append(l.errs, fmt.Errorf(format, a...)) }

func (l *loader) get(k string) string { return strings.TrimSpace(l.env.Getenv(k)) }

func (l *loader) getDefault(k, d string) string {
	if v := l.get(k); v != "" {
		return v
	}
	return d
}

func (l *loader) url(k string) string {
	v := l.get(k)
	if v == "" {
		l.fail("%s is required", k)
		return ""
	}
	u, err := url.Parse(v)
	switch {
	case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
		l.fail("%s must be an http(s) URL with a host", k)
		return ""
	case u.User != nil:
		l.fail("%s must not contain credentials (user:pass@)", k)
		return ""
	case u.RawQuery != "" || u.Fragment != "":
		l.fail("%s must not contain a query or fragment", k)
		return ""
	}
	return strings.TrimRight(v, "/")
}

// secret reads NAME or NAME_FILE (exactly one of them).
func (l *loader) secret(k string) Secret {
	direct, file := l.env.Getenv(k), l.get(k+"_FILE")
	switch {
	case direct != "" && file != "":
		l.fail("set only one of %s and %s_FILE", k, k)
		return ""
	case file != "":
		b, err := l.env.ReadFile(file)
		if err != nil {
			l.fail("%s_FILE: cannot read file: %v", k, pathErr(err))
			return ""
		}
		direct = string(b)
	case direct == "":
		l.fail("%s or %s_FILE is required", k, k)
		return ""
	}
	v := strings.TrimSpace(direct)
	if v == "" {
		l.fail("%s is empty", k)
		return ""
	}
	for _, r := range v {
		if r < 0x21 || r > 0x7e {
			l.fail("%s contains whitespace or non-ASCII characters", k)
			return ""
		}
	}
	return Secret(v)
}

// pathErr drops nothing sensitive but keeps messages short: the OS error only.
func pathErr(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

func (l *loader) duration(k string, def, minimum time.Duration, allowZero bool) time.Duration {
	v := l.get(k)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		if n, e2 := strconv.Atoi(v); e2 == nil && n == 0 && allowZero {
			return 0
		}
		l.fail("%s: %q is not a Go duration (e.g. 90s, 5m, 1h)", k, v)
		return def
	}
	if d == 0 && allowZero {
		return 0
	}
	if d < minimum || d < 0 {
		l.fail("%s: %s is below the minimum %s", k, d, minimum)
		return def
	}
	return d
}

func (l *loader) boolean(k string, def bool) bool {
	v := l.get(k)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		l.fail("%s: %q is not a boolean (true/false)", k, v)
		return def
	}
	return b
}

func (l *loader) priority(k string, def int) int {
	v := l.get(k)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 10 {
		l.fail("%s: %q is not an integer between 0 and 10", k, v)
		return def
	}
	return n
}
