package check

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/archiver"
)

var now = time.Date(2026, 12, 3, 23, 0, 0, 0, time.UTC)

func ago(d time.Duration) *time.Time { t := now.Add(-d); return &t }

func acc(id, mail string, enabled bool, ls *time.Time) archiver.Account {
	return archiver.Account{ID: id, EmailAddress: mail, IsEnabled: enabled, LastSync: ls}
}

func keys(r Result) string {
	var k []string
	for _, f := range r.Findings {
		k = append(k, f.Key)
	}
	return strings.Join(k, ",")
}

var okHealth = archiver.Health{Status: "Healthy", Checks: map[string]string{"database": "Healthy", "sync": "Healthy"}}

func TestEvaluate(t *testing.T) {
	p := Params{StaleAfter: 45 * time.Minute, ExpectedAccounts: -1, Ignore: map[string]bool{"ignored@x.org": true}}
	tests := []struct {
		name     string
		h        archiver.Health
		accounts []archiver.Account
		p        Params
		wantKeys string
		active   int
	}{
		{"all fine", okHealth, []archiver.Account{acc("1", "a@x.org", true, ago(10*time.Minute))}, p, "", 1},
		{"exactly at limit is fine", okHealth, []archiver.Account{acc("1", "a@x.org", true, ago(45*time.Minute))}, p, "", 1},
		{"stale", okHealth, []archiver.Account{acc("1", "a@x.org", true, ago(46*time.Minute))}, p, "account:1", 1},
		{"never synced", okHealth, []archiver.Account{acc("7", "a@x.org", true, nil)}, p, "account:7", 1},
		{"disabled ignored", okHealth, []archiver.Account{acc("1", "a@x.org", false, ago(48*time.Hour)), acc("2", "b@x.org", false, nil)}, p, "", 0},
		{"ignore list case-insensitive", okHealth, []archiver.Account{acc("1", " Ignored@X.org ", true, ago(48*time.Hour))}, p, "", 0},
		{"future lastSync (clock skew)", okHealth, []archiver.Account{acc("1", "a@x.org", true, ago(-5*time.Minute))}, p, "", 1},
		{"health check failing", archiver.Health{Status: "Unhealthy", Checks: map[string]string{"database": "Unhealthy", "sync": "Healthy"}}, nil, p, "health:database", 0},
		{"two checks failing", archiver.Health{Status: "Degraded", Checks: map[string]string{"database": "Degraded", "sync": "Unhealthy"}}, nil, p, "health:database,health:sync", 0},
		{"status only", archiver.Health{Status: "Degraded", Checks: map[string]string{"database": "Healthy"}}, nil, p, "health:status", 0},
		{"healthy case-insensitive", archiver.Health{Status: "healthy", Checks: map[string]string{"x": "HEALTHY"}}, nil, p, "", 0},
		{"expected matches", okHealth, []archiver.Account{acc("1", "a@x.org", true, ago(time.Minute)), acc("2", "b@x.org", false, nil)}, Params{StaleAfter: time.Hour, ExpectedAccounts: 1}, "", 1},
		{"expected differs", okHealth, []archiver.Account{acc("1", "a@x.org", true, ago(time.Minute))}, Params{StaleAfter: time.Hour, ExpectedAccounts: 2}, "count", 1},
		{"expected 0 and none", okHealth, nil, Params{StaleAfter: time.Hour, ExpectedAccounts: 0}, "", 0},
		{"expected counts only monitored", okHealth, []archiver.Account{acc("1", "a@x.org", true, ago(time.Minute)), acc("2", "ignored@x.org", true, ago(time.Minute))}, Params{StaleAfter: time.Hour, ExpectedAccounts: 1, Ignore: map[string]bool{"ignored@x.org": true}}, "", 1},
		{"sorted combination", archiver.Health{Status: "Unhealthy", Checks: map[string]string{"sync": "Unhealthy"}}, []archiver.Account{acc("2", "b@x.org", true, nil), acc("1", "a@x.org", true, nil)}, Params{StaleAfter: time.Hour, ExpectedAccounts: 5}, "account:1,account:2,count,health:sync", 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := Evaluate(now, tc.h, tc.accounts, tc.p)
			if keys(r) != tc.wantKeys {
				t.Errorf("keys = %q, want %q", keys(r), tc.wantKeys)
			}
			if r.ActiveAccounts != tc.active {
				t.Errorf("active = %d, want %d", r.ActiveAccounts, tc.active)
			}
			for _, f := range r.Findings {
				if f.Title == "" || f.Detail == "" {
					t.Errorf("empty title/detail: %+v", f)
				}
			}
		})
	}
}

func TestAPIDown(t *testing.T) {
	f := APIDown(&archiver.Error{Kind: archiver.KindAuth, Status: 401, Msg: "API rejected the token (HTTP 401)"})
	if f.Key != KeyAPI || !strings.Contains(f.Title, "Token") || !strings.Contains(f.Detail, "401") {
		t.Errorf("%+v", f)
	}
	f = APIDown(errors.New("boom"))
	if f.Key != KeyAPI || !strings.Contains(f.Title, "nicht erreichbar") || f.Detail != "boom" {
		t.Errorf("%+v", f)
	}
}
