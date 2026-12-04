// Package archiver is a minimal read-only client for the Mail-Archiver REST API (v1).
package archiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/config"
)

const maxBody = 8 << 20

// Client talks to the Mail-Archiver API. It only issues GET requests.
type Client struct {
	base  *url.URL
	token config.Secret
	hc    *http.Client
}

// New builds a client. insecure disables TLS verification (tests only).
func New(baseURL string, token config.Secret, timeout time.Duration, insecure bool) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("archiver: invalid base URL")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		tr.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // opt-in, documented as test-only
	}
	return &Client{
		base:  u,
		token: token,
		hc: &http.Client{
			Timeout:       timeout,
			Transport:     tr,
			CheckRedirect: checkRedirect,
		},
	}, nil
}

// checkRedirect lets the Bearer token follow only same-origin redirects that do
// not downgrade https to http. Anything else stops at the 3xx response, which
// then surfaces as an unexpected status.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 {
		return http.ErrUseLastResponse
	}
	first := via[0].URL
	if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return http.ErrUseLastResponse
	}
	return nil
}

// Kind classifies a failed API call.
type Kind int

// Failure kinds.
const (
	KindUnreachable Kind = iota // DNS, connect, TLS, timeout
	KindAuth                    // 401/403
	KindStatus                  // any other non-200
	KindDecode                  // 200 with an unparseable body
)

// Error is a sanitized API failure: it never contains URLs, headers or the token.
type Error struct {
	Kind   Kind
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func (c *Client) get(ctx context.Context, path string) (status int, body []byte, err error) {
	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, nil, &Error{Kind: KindUnreachable, Msg: "building request failed"}
	}
	req.Header.Set("Authorization", "Bearer "+c.token.Reveal())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "mail-archiver-watchdog")
	resp, err := c.hc.Do(req)
	if err != nil {
		return 0, nil, &Error{Kind: KindUnreachable, Msg: "API unreachable: " + c.sanitize(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return resp.StatusCode, nil, &Error{Kind: KindUnreachable, Msg: "reading response failed: " + c.sanitize(err)}
	}
	return resp.StatusCode, body, nil
}

// sanitize strips the request URL (net/http embeds it) and any token echo.
func (c *Client) sanitize(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := err.Error()
	if t := c.token.Reveal(); t != "" {
		msg = strings.ReplaceAll(msg, t, "[REDACTED]")
	}
	return msg
}

func statusError(status int) *Error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &Error{Kind: KindAuth, Status: status, Msg: fmt.Sprintf("API rejected the token (HTTP %d)", status)}
	case status >= 300 && status < 400:
		return &Error{Kind: KindStatus, Status: status, Msg: fmt.Sprintf("unexpected redirect (HTTP %d), not followed", status)}
	default:
		return &Error{Kind: KindStatus, Status: status, Msg: fmt.Sprintf("unexpected HTTP status %d", status)}
	}
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	status, body, err := c.get(ctx, path)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return statusError(status)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &Error{Kind: KindDecode, Msg: "API returned invalid JSON"}
	}
	return nil
}

// Health is the /api/v1/health answer.
type Health struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

// Health fetches /api/v1/health. ASP.NET health endpoints answer 503 with the
// same JSON body when something is unhealthy; that body is returned as a normal
// result so the failing check is named instead of a generic "API down".
func (c *Client) Health(ctx context.Context) (Health, error) {
	var h Health
	status, body, err := c.get(ctx, "/api/v1/health")
	if err != nil {
		return h, err
	}
	if status != http.StatusOK && status != http.StatusServiceUnavailable {
		return h, statusError(status)
	}
	if err := json.Unmarshal(body, &h); err != nil || h.Status == "" {
		if status == http.StatusOK {
			return Health{}, &Error{Kind: KindDecode, Msg: "API returned invalid JSON"}
		}
		return Health{}, statusError(status)
	}
	return h, nil
}

// Account is one entry of /api/v1/accounts.
type Account struct {
	ID           string
	Name         string
	EmailAddress string
	Provider     string
	IsEnabled    bool
	LastSync     *time.Time // nil = never synced
}

type rawAccount struct {
	ID           json.RawMessage `json:"id"`
	Name         string          `json:"name"`
	EmailAddress string          `json:"emailAddress"`
	Provider     json.RawMessage `json:"provider"`
	IsEnabled    bool            `json:"isEnabled"`
	LastSync     *string         `json:"lastSync"`
}

// Accounts fetches /api/v1/accounts.
func (c *Client) Accounts(ctx context.Context) ([]Account, error) {
	var raw []rawAccount
	if err := c.getJSON(ctx, "/api/v1/accounts", &raw); err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(raw))
	for _, r := range raw {
		id, ok := idScalar(r.ID)
		if !ok {
			return nil, &Error{Kind: KindDecode, Msg: "API returned an account id that is neither a string nor a number"}
		}
		a := Account{
			ID:           id,
			Name:         r.Name,
			EmailAddress: r.EmailAddress,
			Provider:     scalar(r.Provider),
			IsEnabled:    r.IsEnabled,
		}
		if r.LastSync != nil {
			t, err := ParseLastSync(*r.LastSync)
			if err != nil {
				return nil, &Error{Kind: KindDecode, Msg: "API returned an unparseable lastSync"}
			}
			a.LastSync = t
		}
		out = append(out, a)
	}
	return out, nil
}

// idScalar decodes a JSON string or number. Missing and null values give ""
// (ok). Objects, arrays and booleans are rejected: an id is used as a state key
// and shown in alerts, so it must be a plain scalar.
func idScalar(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String(), true
	}
	return "", false
}

// scalar is idScalar for informational values: anything that is not a string
// or number becomes "?" instead of leaking raw JSON into messages.
func scalar(raw json.RawMessage) string {
	s, ok := idScalar(raw)
	if !ok {
		return "?"
	}
	return s
}

// Stats is the /api/v1/stats answer. DatabaseSizeInMB is a string in the API.
type Stats struct {
	Emails           int64
	Accounts         int64
	Attachments      int64
	DatabaseSizeInMB string
}

// Stats fetches /api/v1/stats.
func (c *Client) Stats(ctx context.Context) (Stats, error) {
	var raw struct {
		Emails           int64           `json:"emails"`
		Accounts         int64           `json:"accounts"`
		Attachments      int64           `json:"attachments"`
		DatabaseSizeInMB json.RawMessage `json:"databaseSizeInMB"`
	}
	if err := c.getJSON(ctx, "/api/v1/stats", &raw); err != nil {
		return Stats{}, err
	}
	return Stats{
		Emails: raw.Emails, Accounts: raw.Accounts, Attachments: raw.Attachments,
		DatabaseSizeInMB: scalar(raw.DatabaseSizeInMB),
	}, nil
}

// ParseLastSync parses the API timestamp. The API sends UTC without a zone
// ("2026-12-03T22:34:41.019764"); a zone suffix is honoured if present. Empty
// strings and the zero date mean "never synced" and return nil.
func ParseLastSync(s string) (*time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.ParseInLocation("2006-01-02T15:04:05", s, time.UTC)
		if err != nil {
			return nil, fmt.Errorf("invalid timestamp %q", s)
		}
	}
	t = t.UTC()
	if t.Year() <= 1 {
		return nil, nil
	}
	return &t, nil
}
