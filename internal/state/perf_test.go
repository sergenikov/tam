package state

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sergenikov/tam/internal/claudefs"
)

// buildPerfFixture creates 50 live sessions with small transcripts, plus 3
// large transcripts built as sparse files (hundreds of MB of holes) padded
// with valid JSONL lines near the end.
func buildPerfFixture(tb testing.TB) (*fixture, []string) {
	tb.Helper()
	t, ok := tb.(*testing.T)
	if !ok {
		t = &testing.T{}
	}
	f := &fixture{t: t, root: tb.TempDir(), live: map[int]bool{}}
	_ = os.MkdirAll(filepath.Join(f.root, "sessions"), 0o755)
	var large []string
	for i := 0; i < 50; i++ {
		pid := 1000 + i
		sid := fmt.Sprintf("perf-%02d", i)
		writeSession(tb, f.root, pid, sid)
		f.live[pid] = true
		dir := filepath.Join(f.root, "projects", "-w-"+sid)
		_ = os.MkdirAll(dir, 0o755)
		p := filepath.Join(dir, sid+".jsonl")
		var b strings.Builder
		for j := 0; j < 30; j++ {
			b.WriteString(jsonLine(fmt.Sprintf("prompt %d", j)))
			b.WriteString(toolLine(j))
		}
		if i < 3 {
			// Sparse: a 300 MB hole, then real lines at the end.
			fh, err := os.Create(p)
			if err != nil {
				tb.Fatal(err)
			}
			const hole = 300 << 20
			if err := fh.Truncate(hole); err != nil {
				tb.Fatal(err)
			}
			if _, err := fh.WriteAt([]byte("\n"+b.String()), hole); err != nil {
				tb.Fatal(err)
			}
			fh.Close()
			large = append(large, p)
			continue
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	return f, large
}

func writeSession(tb testing.TB, root string, pid int, sid string) {
	b, _ := json.Marshal(map[string]any{"pid": pid, "sessionId": sid, "cwd": "/w/" + sid, "startedAt": 1700000000000,
		"procStart": fmt.Sprint(pid), "status": "busy", "kind": "interactive", "name": sid})
	if err := os.WriteFile(filepath.Join(root, "sessions", fmt.Sprintf("%d.json", pid)), b, 0o600); err != nil {
		tb.Fatal(err)
	}
}

func jsonLine(prompt string) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "gitBranch": "main", "timestamp": "2026-01-01T00:00:00Z",
		"message": map[string]any{"role": "user", "content": prompt}})
	return string(b) + "\n"
}

func toolLine(i int) string {
	b, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": "2026-01-01T00:00:01Z",
		"message": map[string]any{"role": "assistant", "content": []any{
			map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": fmt.Sprintf("make test %d", i)}}}}})
	return string(b) + "\n"
}

func TestPerfFirstSnapshot(t *testing.T) {
	f, _ := buildPerfFixture(t)
	s := f.store(nil, "", nil)
	start := time.Now()
	snap := s.Load(context.Background())
	first := time.Since(start)
	if len(snap.Sessions) != 50 {
		t.Fatalf("sessions = %d", len(snap.Sessions))
	}
	if first > 100*time.Millisecond {
		t.Fatalf("first snapshot took %v (> 100ms)", first)
	}
	start = time.Now()
	s.LoadTranscripts()
	tails := time.Since(start)
	t.Logf("first snapshot %v, transcript tails %v", first, tails)
	if tails > time.Second {
		t.Fatalf("transcript tails took %v", tails)
	}
	for _, x := range s.Snapshot().Sessions {
		if x.LastPrompt != "prompt 29" {
			t.Fatalf("%s last prompt = %q", x.ID, x.LastPrompt)
		}
	}
}

// TestPerfIncrementalIndependentOfSize checks that reading an appended line
// costs about the same for a 300 MB transcript as for a small one.
func TestPerfIncrementalIndependentOfSize(t *testing.T) {
	f, large := buildPerfFixture(t)
	small := filepath.Join(f.root, "projects", "-w-perf-10", "perf-10.jsonl")
	measure := func(p string) time.Duration {
		tl := claudefs.NewTail(p)
		if _, err := tl.Update(); err != nil {
			t.Fatal(err)
		}
		var total time.Duration
		for i := 0; i < 50; i++ {
			fh, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
			fh.WriteString(jsonLine(fmt.Sprintf("more %d", i)))
			fh.Close()
			start := time.Now()
			changed, err := tl.Update()
			total += time.Since(start)
			if err != nil || !changed {
				t.Fatalf("update: %v %v", changed, err)
			}
		}
		return total / 50
	}
	ds, dl := measure(small), measure(large[0])
	t.Logf("incremental update: small %v, 300MB sparse %v", ds, dl)
	if dl > 5*time.Millisecond && dl > 10*ds {
		t.Fatalf("incremental cost grows with file size: small %v large %v", ds, dl)
	}
}

func BenchmarkLoad50(b *testing.B) {
	f, _ := buildPerfFixture(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := f.store(nil, "", nil)
		s.Load(context.Background())
	}
}

func BenchmarkLoadTranscripts50(b *testing.B) {
	f, _ := buildPerfFixture(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := f.store(nil, "", nil)
		s.Load(context.Background())
		s.LoadTranscripts()
	}
}
