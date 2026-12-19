package state

import (
	"testing"
	"time"
)

func TestSortTmuxFirst(t *testing.T) {
	loc := &TmuxLoc{PaneID: "%1"}
	ss := []Session{
		{Key: "a", StartedAt: time.Unix(1, 0)},
		{Key: "b", StartedAt: time.Unix(2, 0), Tmux: loc},
		{Key: "c", StartedAt: time.Unix(3, 0)},
		{Key: "d", StartedAt: time.Unix(4, 0), Tmux: loc},
	}
	SortStarted(ss)
	SortTmuxFirst(ss)
	got := ""
	for _, s := range ss {
		got += s.Key
	}
	if got != "bdac" {
		t.Fatalf("order %q, want bdac", got)
	}
}
