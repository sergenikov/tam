package textutil

import "testing"

func TestSanitize(t *testing.T) {
	cases := map[string]string{
		"plain":                             "plain",
		"a\x1b[31mred\x1b[0m b":             "ared b",
		"title\x1b]0;evil\x07 ok":           "title ok",
		"osc\x1b]52;c;ZXZpbA==\x1b\\x":      "oscx",
		"multi\nline\ttext":                 "multi line text",
		"bell\x07 nul\x00":                  "bell nul",
		"  spaced   out  ":                  "spaced out",
		"rtl\u202eoverride":                 "rtloverride",
		"csi8\u009b2Jafter":                 "csi8after",
		"unicode ✓ ok":                      "unicode ✓ ok",
		"\x1b(Bcharset":                     "charset",
		"trailing esc \x1b":                 "trailing esc",
		"bad utf8 \xff\xfe here":            "bad utf8 here",
		"carriage\r\nreturn":                "carriage return",
		"\x1b[38;2;255;0;0mtruecolor\x1b[m": "truecolor",
	}
	for in, want := range cases {
		if got := Sanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTruncate(t *testing.T) {
	if got := Truncate("hello world", 5); got != "hell…" {
		t.Errorf("got %q", got)
	}
	if got := Truncate("héllo", 10); got != "héllo" {
		t.Errorf("got %q", got)
	}
	if got := Truncate("abc", 0); got != "" {
		t.Errorf("got %q", got)
	}
}
