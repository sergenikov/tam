package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/sergenikov/tam/internal/config"
	"github.com/sergenikov/tam/internal/state"
)

func TestResolve(t *testing.T) {
	ss := []state.Session{{ID: "5c5a08f6-aaaa"}, {ID: "58b51746-bbbb"}, {ID: "230c02d2-cccc"}}
	cases := []struct {
		arg  string
		want string
		err  bool
	}{
		{"1", "5c5a08f6-aaaa", false},
		{"3", "230c02d2-cccc", false},
		{"4", "", true},
		{"0", "", true},
		{"5c", "5c5a08f6-aaaa", false},
		{"230c02d2", "230c02d2-cccc", false},
		{"5", "", true}, // index out of range (numeric args are indexes)
		{"58b5", "58b51746-bbbb", false},
		{"zz", "", true},
	}
	for _, c := range cases {
		got, err := resolve(ss, c.arg)
		if (err != nil) != c.err || (err == nil && got.ID != c.want) {
			t.Errorf("resolve(%q) = %q, %v", c.arg, got.ID, err)
		}
	}
	amb := []state.Session{{ID: "abc1"}, {ID: "abc2"}}
	if _, err := resolve(amb, "abc"); err == nil {
		t.Error("ambiguous prefix should error")
	}
}

func TestViewerOptions(t *testing.T) {
	c := config.Default().Viewer
	o := viewerOptions(c, &globals{})
	if o.Mode != "auto" || o.Pin != "" || o.OnNoViewer != "launch" {
		t.Fatalf("defaults: %+v", o)
	}
	if o := viewerOptions(c, &globals{viewer: "off"}); o.Mode != "off" {
		t.Fatalf("off: %+v", o)
	}
	if o := viewerOptions(c, &globals{viewer: "pts/7"}); o.Mode != "auto" || o.Pin != "pts/7" {
		t.Fatalf("pin: %+v", o)
	}
	c.Mode = "off"
	if o := viewerOptions(c, &globals{viewer: "auto"}); o.Mode != "auto" {
		t.Fatalf("flag overrides config: %+v", o)
	}
}

func TestViewerWithPopupIsAnError(t *testing.T) {
	if code := run([]string{"--popup", "--viewer", "auto"}); code != 2 {
		t.Fatalf("exit code %d", code)
	}
}

func TestGlyphMode(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"TERM": "xterm-256color", "LANG": "en_US.UTF-8"}, "emoji"},
		{map[string]string{"TERM": "tmux-256color", "LANG": "C.UTF-8"}, "emoji"},
		{map[string]string{"TERM": "xterm", "LC_CTYPE": "en_US.utf8"}, "emoji"},
		{map[string]string{"TERM": "linux", "LANG": "en_US.UTF-8"}, "text"},
		{map[string]string{"TERM": "vt100", "LANG": "en_US.UTF-8"}, "text"},
		{map[string]string{"TERM": "xterm", "LANG": "C"}, "text"},
		{map[string]string{"TERM": "xterm"}, "text"},
		{map[string]string{"TERM": "xterm", "LC_ALL": "C", "LANG": "en_US.UTF-8"}, "text"},
		{map[string]string{"TERM": "linux", "TAM_GLYPHS": "emoji"}, "emoji"},
		{map[string]string{"TERM": "xterm", "LANG": "en_US.UTF-8", "TAM_GLYPHS": "text"}, "text"},
		{map[string]string{"TERM": "xterm", "LANG": "en_US.UTF-8", "TAM_GLYPHS": "nope"}, "emoji"},
	} {
		if got := glyphMode(func(k string) string { return c.env[k] }, logger); got != c.want {
			t.Errorf("%v: %s, want %s", c.env, got, c.want)
		}
	}
}

func TestResolveFolded(t *testing.T) {
	ss := []state.Session{
		{ID: "5448fe51-aaaa", ParkedJobID: "448e95a9", Bg: &state.Member{ID: "448e95a9-bbbb", JobID: "448e95a9"}},
		{ID: "9e96e059-cccc", Kind: "bg", JobID: "314e908a"},
	}
	for arg, want := range map[string]string{"5448f": "5448fe51-aaaa", "448e95a9": "5448fe51-aaaa", "448e": "5448fe51-aaaa", "314e908a": "9e96e059-cccc"} {
		got, err := resolve(ss, arg)
		if err != nil || got.ID != want {
			t.Errorf("resolve(%q) = %q, %v", arg, got.ID, err)
		}
	}
}

func TestPrintList(t *testing.T) {
	now := time.Now()
	ss := []state.Session{
		{ID: "aaaa1111", Title: "Folded", Status: state.Working, Project: "tam", PID: 1,
			Commands:  []state.Command{{Label: "go test"}, {Label: "tail"}},
			Subagents: []state.Subagent{{Type: "general-purpose", Description: "Review", State: state.AgentRunning, Depth: 1}}},
		{ID: "bbbb2222", Title: "Lone", Kind: "bg", Status: state.Idle, PID: 2},
		{ID: "cccc3333", Title: "Left", Parked: true, Status: state.Idle, PID: 3},
	}
	var b strings.Builder
	printList(&b, ss, now)
	out := b.String()
	for _, s := range []string{"CMD", "$ go test +1", "  └ general-purpose: Review", "running", "[bg] Lone", "[parked] Left"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q:\n%s", s, out)
		}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[3], "2 ") || !strings.HasPrefix(lines[4], "3 ") {
		t.Errorf("numbering:\n%s", out)
	}
	b.Reset()
	printList(&b, ss[1:], now)
	if strings.Contains(b.String(), "CMD") {
		t.Errorf("CMD column without commands:\n%s", b.String())
	}
	js, _ := json.Marshal(ss[0])
	for _, s := range []string{`"commands":[{"pid":0,"label":"go test"`, `"subagents":[`} {
		if !strings.Contains(string(js), s) {
			t.Errorf("json lacks %s: %s", s, js)
		}
	}
	if strings.Contains(string(js), `"args"`) {
		t.Errorf("json has args without args mode: %s", js)
	}
}
