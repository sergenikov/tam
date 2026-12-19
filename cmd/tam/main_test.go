package main

import (
	"io"
	"log/slog"
	"testing"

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
	if o.Mode != "auto" || o.Pin != "" || o.Follow || o.OnNoViewer != "launch" {
		t.Fatalf("defaults: %+v", o)
	}
	if o := viewerOptions(c, &globals{viewer: "off", follow: true}); o.Mode != "off" || !o.Follow {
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
