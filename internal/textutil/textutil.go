// Package textutil holds small string helpers shared by the other packages:
// stripping terminal control sequences from untrusted text and truncation.
package textutil

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sanitize removes ANSI/VT escape sequences and control characters from s so
// externally sourced text (session names, cwd, tmux names, transcript text,
// model output) can't move the cursor or change terminal state when rendered.
// Newlines and tabs become spaces; runs of whitespace are collapsed.
func Sanitize(s string) string {
	if s == "" {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		switch {
		case r == 0x1b: // ESC: skip the whole sequence
			i += size
			i = skipEscape(s, i)
			continue
		case r == 0x9b: // 8-bit CSI
			i += size
			i = skipCSI(s, i)
			continue
		case r == '\n' || r == '\r' || r == '\t' || r == '\v' || r == '\f':
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		case unicode.IsControl(r) || r == 0x2028 || r == 0x2029 || isBidi(r):
			// dropped
		default:
			if r == ' ' {
				if lastSpace {
					i += size
					continue
				}
				lastSpace = true
			} else {
				lastSpace = false
			}
			b.WriteRune(r)
		}
		i += size
	}
	return strings.TrimSpace(b.String())
}

func isBidi(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

// skipEscape skips the remainder of an escape sequence that started with ESC
// at s[i-1]. It handles CSI, OSC/DCS/APC/PM/SOS strings and two-byte forms.
func skipEscape(s string, i int) int {
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return skipCSI(s, i+1)
	case ']', 'P', '_', '^', 'X':
		// string terminated by BEL or ST (ESC \)
		for j := i + 1; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	default:
		// intermediate bytes 0x20-0x2f then a final byte
		j := i
		for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2f {
			j++
		}
		if j < len(s) {
			j++
		}
		return j
	}
}

func skipCSI(s string, i int) int {
	for i < len(s) {
		c := s[i]
		i++
		if c >= 0x40 && c <= 0x7e {
			return i
		}
	}
	return i
}

// Truncate shortens s to at most n runes, appending "…" when cut.
func Truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if n == 1 {
		return "…"
	}
	runes := []rune(s)
	return strings.TrimRight(string(runes[:n-1]), " ") + "…"
}
