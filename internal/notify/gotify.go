package notify

import (
	"bytes"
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
	"github.com/virtualben89/mail-archiver-watchdog/internal/textutil"
)

// Message is one Gotify notification.
type Message struct {
	Title    string
	Body     string // markdown
	Priority int
}

// Sender delivers messages.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// PermanentError is returned by Send when Gotify rejected the message itself
// (HTTP 4xx other than 408/429, 401/403/404 excluded because those point at
// the configuration, not at the message). Retrying the same message cannot
// succeed, so the Outbox drops it instead of blocking the queue.
type PermanentError struct {
	Status int
	Msg    string
}

func (e *PermanentError) Error() string { return e.Msg }

// permanentStatus says whether an HTTP status means "this message will never be accepted".
func permanentStatus(code int) bool {
	if code < 400 || code >= 500 {
		return false
	}
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, // transient
		http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound: // wrong token/URL: fix the config, keep the alerts
		return false
	}
	return true
}

// Gotify posts to {url}/message with an application token.
type Gotify struct {
	endpoint string
	token    config.Secret
	hc       *http.Client
}

// NewGotify builds a client. insecure disables TLS verification (tests only).
func NewGotify(baseURL string, token config.Secret, timeout time.Duration, insecure bool) (*Gotify, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("gotify: invalid URL")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/message"
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		tr.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // opt-in, documented as test-only
	}
	return &Gotify{
		endpoint: u.String(),
		token:    token,
		hc: &http.Client{
			Timeout:   timeout,
			Transport: tr,
			// The app token must never be replayed elsewhere: no redirects at all.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

type payload struct {
	Title    string         `json:"title"`
	Message  string         `json:"message"`
	Priority int            `json:"priority"`
	Extras   map[string]any `json:"extras"`
}

// Send posts one message. Errors never contain the URL or the token.
func (g *Gotify) Send(ctx context.Context, m Message) error {
	body, err := json.Marshal(payload{
		Title:    textutil.Clean(m.Title, textutil.MaxTitle),
		Message:  textutil.TruncateBytes(m.Body, textutil.MaxBody),
		Priority: m.Priority,
		Extras: map[string]any{
			"client::display": map[string]string{"contentType": "text/markdown"},
		},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("gotify: building request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Gotify-Key", g.token.Reveal())
	req.Header.Set("User-Agent", "mail-archiver-watchdog")
	resp, err := g.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("gotify unreachable: %s", strings.ReplaceAll(err.Error(), g.token.Reveal(), "[REDACTED]"))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	// Gotify errors look like {"error":"Unauthorized","errorCode":401,"errorDescription":"..."}.
	var ge struct {
		Error       string `json:"error"`
		Description string `json:"errorDescription"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = json.Unmarshal(b, &ge)
	msg := fmt.Sprintf("gotify rejected the message (HTTP %d)", resp.StatusCode)
	if ge.Error != "" {
		msg += ": " + g.scrub(ge.Error, 80)
	}
	if ge.Description != "" {
		msg += ": " + g.scrub(ge.Description, 160)
	}
	if permanentStatus(resp.StatusCode) {
		return &PermanentError{Status: resp.StatusCode, Msg: msg}
	}
	return errors.New(msg)
}

// scrub removes the token from a remote string first and only then shortens it
// (rune-safe, single line), so a token cut in half by the limit cannot leak.
func (g *Gotify) scrub(s string, max int) string {
	if tok := g.token.Reveal(); tok != "" {
		s = strings.ReplaceAll(s, tok, "[REDACTED]")
	}
	return textutil.Clean(s, max)
}
