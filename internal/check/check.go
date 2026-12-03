// Package check turns Mail-Archiver API results into findings.
package check

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/virtualben89/mail-archiver-watchdog/internal/archiver"
)

// Finding is one problem. Key identifies it across cycles.
type Finding struct {
	Key    string
	Title  string
	Detail string
}

// Finding keys.
const (
	KeyAPI   = "api"
	KeyCount = "count"
)

// Params controls the evaluation.
type Params struct {
	StaleAfter       time.Duration
	ExpectedAccounts int             // < 0 = not set
	Ignore           map[string]bool // lower-case email addresses
}

// Result is the outcome of one evaluation.
type Result struct {
	Findings []Finding
	// ActiveAccounts counts enabled, non-ignored accounts.
	ActiveAccounts int
}

// APIDown builds the single finding for an unreachable or rejecting API.
func APIDown(err error) Finding {
	title := "Mail-Archiver API nicht erreichbar"
	var ae *archiver.Error
	if errors.As(err, &ae) && ae.Kind == archiver.KindAuth {
		title = "Mail-Archiver API lehnt den Token ab"
	}
	return Finding{Key: KeyAPI, Title: title, Detail: err.Error()}
}

// Evaluate checks health and accounts against the parameters. now should be UTC.
func Evaluate(now time.Time, h archiver.Health, accounts []archiver.Account, p Params) Result {
	var fs []Finding

	// Health: name every failing check; fall back to the overall status.
	failing := 0
	for name, st := range h.Checks {
		if !healthy(st) {
			failing++
			fs = append(fs, Finding{
				Key:    "health:" + name,
				Title:  fmt.Sprintf("Health-Check %q: %s", name, st),
				Detail: fmt.Sprintf("Check `%s` meldet `%s` (Gesamtstatus `%s`).", name, st, h.Status),
			})
		}
	}
	if failing == 0 && !healthy(h.Status) {
		fs = append(fs, Finding{
			Key:    "health:status",
			Title:  fmt.Sprintf("Health-Status: %s", h.Status),
			Detail: fmt.Sprintf("Gesamtstatus `%s`, alle einzelnen Checks sind gesund.", h.Status),
		})
	}

	active := 0
	for _, a := range accounts {
		if !a.IsEnabled || p.Ignore[strings.ToLower(strings.TrimSpace(a.EmailAddress))] {
			continue
		}
		active++
		who := a.EmailAddress
		if who == "" {
			who = a.Name
		}
		key := "account:" + a.ID
		switch {
		case a.LastSync == nil:
			fs = append(fs, Finding{Key: key, Title: "Postfach nie synchronisiert: " + who,
				Detail: fmt.Sprintf("Postfach `%s` (ID %s) wurde noch nie synchronisiert.", who, a.ID)})
		case now.Sub(*a.LastSync) > p.StaleAfter:
			age := now.Sub(*a.LastSync).Round(time.Minute)
			fs = append(fs, Finding{Key: key, Title: "Sync veraltet: " + who,
				Detail: fmt.Sprintf("Postfach `%s` (ID %s): letzter Sync vor %s (%s UTC), Grenze %s.",
					who, a.ID, age, a.LastSync.Format("2006-01-02 15:04"), p.StaleAfter)})
		}
	}
	if p.ExpectedAccounts >= 0 && active != p.ExpectedAccounts {
		fs = append(fs, Finding{Key: KeyCount, Title: "Anzahl aktiver Postfächer weicht ab",
			Detail: fmt.Sprintf("Aktive Postfächer: %d, erwartet: %d.", active, p.ExpectedAccounts)})
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].Key < fs[j].Key })
	return Result{Findings: fs, ActiveAccounts: active}
}

func healthy(s string) bool { return strings.EqualFold(strings.TrimSpace(s), "Healthy") }
