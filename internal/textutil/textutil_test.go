package textutil

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanControlChars(t *testing.T) {
	got := Clean("a\r\nb\tc\x1b[31md\u2028e\u202ef", 0)
	if strings.ContainsAny(got, "\r\n\t\x1b\u2028\u202e") {
		t.Fatalf("control characters survived: %q", got)
	}
	if got != "a  b c [31md e f" {
		t.Fatalf("got %q", got)
	}
}

func TestCleanTruncatesRuneSafely(t *testing.T) {
	in := strings.Repeat("ä", 500)
	got := Clean(in, 120)
	if utf8.RuneCountInString(got) != 120 || !strings.HasSuffix(got, "…") || !utf8.ValidString(got) {
		t.Fatalf("bad truncation: %d runes, valid=%v", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
	if Clean("short", 120) != "short" {
		t.Fatal("short string changed")
	}
	if got := Clean("exactly", 7); got != "exactly" {
		t.Fatalf("got %q", got)
	}
}

func TestCleanInvalidUTF8(t *testing.T) {
	if got := Clean("a\xffb", 0); !utf8.ValidString(got) {
		t.Fatalf("invalid utf8 kept: %q", got)
	}
}

func TestEscape(t *testing.T) {
	cases := map[string]string{
		"`x`":            "\\`x\\`",
		"**bold**":       "\\*\\*bold\\*\\*",
		"[a](http://x)":  "\\[a\\]\\(http://x\\)",
		"![i](http://x)": "\\!\\[i\\]\\(http://x\\)",
		"- item":         "\\- item",
		"+ item":         "\\+ item",
		"1. item":        "1\\. item",
		"812.37 MB":      "812.37 MB",
		"a-b 1.5":        "a-b 1.5",
		"<b>x</b>":       "\\<b\\>x\\</b\\>",
		"# h":            "\\# h",
		"a|b~c_d\\e":     "a\\|b\\~c\\_d\\\\e",
	}
	for in, want := range cases {
		if got := Escape(in); got != want {
			t.Errorf("Escape(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTruncateBytes(t *testing.T) {
	s := strings.Repeat("ä", 1000)
	got := TruncateBytes(s, 100)
	if len(got) > 100 || !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Fatalf("len=%d valid=%v", len(got), utf8.ValidString(got))
	}
	if TruncateBytes("abc", 100) != "abc" {
		t.Fatal("short string changed")
	}
}
