package claudefs

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Synthetic fixtures only: nothing here is copied from real Claude data.

func TestParseSessionFileFull(t *testing.T) {
	data := `{"pid":4242,"sessionId":"11111111-2222-3333-4444-555555555555","cwd":"/home/u/dev/proj",
	"startedAt":1700000000000,"procStart":"123456","version":"2.1.352","kind":"interactive","entrypoint":"cli",
	"pidDomain":"linux:abc:pid:[4026531836]","name":"Synthetic name","nameSource":"auto","status":"waiting",
	"waitingFor":"approve Bash","tmux":"work:@3.%4","updatedAt":1700000005000,"statusUpdatedAt":1700000004000,
	"peerFeatures":["x"],"futureField":{"nested":true}}`
	sf, err := ParseSessionFile([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if sf.PID != 4242 || sf.SessionID == "" || sf.Cwd != "/home/u/dev/proj" || sf.ProcStart != "123456" ||
		sf.Kind != "interactive" || sf.Status != "waiting" || sf.WaitingFor != "approve Bash" ||
		sf.Tmux != "work:@3.%4" || sf.Name != "Synthetic name" || sf.Version != "2.1.352" {
		t.Fatalf("got %+v", sf)
	}
	if !sf.StartedAt.Equal(time.UnixMilli(1700000000000)) || !sf.UpdatedAt.Equal(time.UnixMilli(1700000005000)) {
		t.Fatalf("times: %v %v", sf.StartedAt, sf.UpdatedAt)
	}
}

func TestParseSessionFileMinimalOldVersion(t *testing.T) {
	sf, err := ParseSessionFile([]byte(`{"pid":77,"sessionId":"abc","cwd":"/x","startedAt":1700000000000}`))
	if err != nil {
		t.Fatal(err)
	}
	if sf.PID != 77 || sf.ProcStart != "" || sf.Status != "" || sf.Tmux != "" {
		t.Fatalf("got %+v", sf)
	}
}

func TestParseSessionFileTolerant(t *testing.T) {
	// Wrong types for some fields must not discard the others.
	sf, err := ParseSessionFile([]byte(`{"pid":"88","sessionId":"abc","status":42,"procStart":99,"waitingFor":{"tool":"Bash"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if sf.PID != 88 || sf.SessionID != "abc" || sf.Status != "" || sf.ProcStart != "99" || sf.WaitingFor != "Bash" {
		t.Fatalf("got %+v", sf)
	}
	for _, bad := range []string{`not json`, `[]`, `{"sessionId":"x"}`, ``} {
		if _, err := ParseSessionFile([]byte(bad)); err == nil {
			t.Errorf("want error for %q", bad)
		}
	}
}

func TestListSessionFiles(t *testing.T) {
	root := t.TempDir()
	dir := SessionsDir(root)
	_ = os.MkdirAll(dir, 0o755)
	for _, n := range []string{"10.json", "11.json", "11.deadbeef.key", "notes.json", "12.json.tmp"} {
		_ = os.WriteFile(filepath.Join(dir, n), []byte("{}"), 0o600)
	}
	got, err := ListSessionFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || filepath.Base(got[0]) != "10.json" || filepath.Base(got[1]) != "11.json" {
		t.Fatalf("got %v", got)
	}
}

func TestDomainMatches(t *testing.T) {
	ids := []string{"0123456789abcdef0123456789abcdef"}
	ns := "pid:[4026532223]"
	cases := []struct {
		d    string
		want bool
	}{
		{"", true},
		{"linux:0123456789abcdef0123456789abcdef:pid:[4026532223]", true},
		{"linux:0123456789abcdef0123456789abcdef:pid:[1]", false},
		{"linux:ffff:pid:[4026532223]", false},
		{"darwin:whatever", true},
	}
	for _, c := range cases {
		if got := DomainMatches(c.d, ids, ns); got != c.want {
			t.Errorf("DomainMatches(%q) = %v", c.d, got)
		}
	}
}

func TestRoots(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/cfg/claude")
	got := Roots([]string{"/extra", "/cfg/claude/"})
	if len(got) != 2 || got[0] != "/cfg/claude" || got[1] != "/extra" {
		t.Fatalf("got %v", got)
	}
}

// --- transcript fixtures ---

func line(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b) + "\n"
}

func userText(text string, extra map[string]any) string {
	m := map[string]any{"type": "user", "gitBranch": "main", "cwd": "/w", "timestamp": "2026-01-01T00:00:00.000Z",
		"message": map[string]any{"role": "user", "content": text}}
	for k, v := range extra {
		m[k] = v
	}
	return line(m)
}

func toolResult(size int) string {
	return line(map[string]any{"type": "user", "timestamp": "2026-01-01T00:00:01.000Z",
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": strings.Repeat("x", size)}}}})
}

func assistant(text, tool string, input map[string]any, branch string) string {
	var blocks []any
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": text})
	}
	if tool != "" {
		blocks = append(blocks, map[string]any{"type": "tool_use", "id": "t1", "name": tool, "input": input})
	}
	return line(map[string]any{"type": "assistant", "gitBranch": branch, "timestamp": "2026-01-01T00:00:02.000Z",
		"message": map[string]any{"role": "assistant", "content": blocks}})
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestTailBasics(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	content := line(map[string]any{"type": "file-history-snapshot"}) +
		userText("Fix the flaky upload test", nil) +
		userText("meta stuff", map[string]any{"isMeta": true}) +
		userText("sidechain prompt", map[string]any{"isSidechain": true}) +
		userText("compaction summary text", map[string]any{"isCompactSummary": true, "isVisibleInTranscriptOnly": true}) +
		assistant("Looking at the test now.", "Read", map[string]any{"file_path": "/w/upload_test.go"}, "fix/upload") +
		toolResult(200_000) + // huge tool result line (> 64 KiB)
		assistant("", "Bash", map[string]any{"command": "go test ./... " + strings.Repeat("-v ", 100)}, "fix/upload") +
		line(map[string]any{"type": "ai-title", "aiTitle": "Fix upload \x1b[31mtest"}) +
		userText("<system-reminder>ignore me</system-reminder>Now run lint", nil)
	writeFile(t, p, content)

	tl := NewTail(p)
	changed, err := tl.Update()
	if err != nil || !changed {
		t.Fatalf("update: %v %v", changed, err)
	}
	if tl.FirstPrompt() != "Fix the flaky upload test" {
		t.Errorf("first prompt = %q", tl.FirstPrompt())
	}
	if tl.LastUserPrompt() != "Now run lint" {
		t.Errorf("last prompt = %q", tl.LastUserPrompt())
	}
	if tl.Branch() != "main" { // newest entry with a branch is the last user prompt
		t.Errorf("branch = %q", tl.Branch())
	}
	if tl.AITitle() != "Fix upload test" {
		t.Errorf("ai title = %q", tl.AITitle())
	}
	items := tl.Items()
	var kinds []string
	for _, it := range items {
		kinds = append(kinds, fmt.Sprintf("%d:%s", it.Kind, it.String()))
	}
	if len(items) != 5 {
		t.Fatalf("items = %v", kinds)
	}
	if items[2].Tool != "Read" || items[2].Text != "/w/upload_test.go" {
		t.Errorf("read item = %+v", items[2])
	}
	if items[3].Tool != "Bash" || len([]rune(items[3].Text)) > 120 {
		t.Errorf("bash item = %+v", items[3])
	}
	for _, it := range items {
		if strings.Contains(it.Text, "xxxx") || strings.Contains(it.Text, "ignore me") || strings.Contains(it.Text, "sidechain") || strings.Contains(it.Text, "meta stuff") || strings.Contains(it.Text, "compaction") {
			t.Errorf("leaked item %+v", it)
		}
	}
	if n := tl.TakeNewItems(); n != 5 {
		t.Errorf("new items = %d", n)
	}
	if calls := tl.LastToolCalls(5); len(calls) != 2 || calls[1].Tool != "Bash" {
		t.Errorf("tool calls = %+v", calls)
	}

	// No change: nothing new.
	if changed, _ := tl.Update(); changed {
		t.Error("unexpected change")
	}

	// Partial line is held until completed.
	half := assistant("Lint passes.", "", nil, "fix/upload")
	appendFile(t, p, half[:20])
	if changed, _ := tl.Update(); changed {
		t.Error("partial line should not parse")
	}
	appendFile(t, p, half[20:])
	if changed, _ := tl.Update(); !changed {
		t.Error("completed line should parse")
	}
	items = tl.Items()
	if items[len(items)-1].Text != "Lint passes." {
		t.Errorf("last item = %+v", items[len(items)-1])
	}
	if tl.Branch() != "fix/upload" {
		t.Errorf("branch = %q", tl.Branch())
	}
}

func TestTailStartsMidFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.jsonl")
	var b strings.Builder
	b.WriteString(userText("the very first prompt", nil))
	for b.Len() < InitialWindow*2 {
		b.WriteString(toolResult(50_000))
	}
	b.WriteString(userText("recent prompt", nil))
	writeFile(t, p, b.String())

	tl := NewTail(p)
	if _, err := tl.Update(); err != nil {
		t.Fatal(err)
	}
	if tl.LastUserPrompt() != "recent prompt" {
		t.Errorf("last = %q", tl.LastUserPrompt())
	}
	if tl.FirstPrompt() != "" || !tl.NeedsFirstPromptScan() {
		t.Error("first prompt should need a scan")
	}
	tl.ScanFirstPrompt()
	if tl.FirstPrompt() != "the very first prompt" {
		t.Errorf("first = %q", tl.FirstPrompt())
	}
	for _, it := range tl.Items() {
		if it.Kind == UserPrompt && it.Text == "the very first prompt" {
			t.Error("tail read should not include the start of the file")
		}
	}
}

func TestTailTruncationAndRotation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	writeFile(t, p, userText("one", nil)+userText("two", nil))
	tl := NewTail(p)
	_, _ = tl.Update()
	if tl.LastUserPrompt() != "two" {
		t.Fatal(tl.LastUserPrompt())
	}
	// Truncate (shrink): reset and re-read.
	writeFile(t, p, userText("three", nil))
	if changed, _ := tl.Update(); !changed || tl.LastUserPrompt() != "three" || len(tl.Items()) != 1 {
		t.Fatalf("after truncate: %q %d", tl.LastUserPrompt(), len(tl.Items()))
	}
	// Replace with a different, larger file (rename over).
	tmp := filepath.Join(dir, "new.jsonl")
	writeFile(t, tmp, userText("four", nil)+userText("five", nil)+userText("six", nil))
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	if changed, _ := tl.Update(); !changed || tl.LastUserPrompt() != "six" || len(tl.Items()) != 3 {
		t.Fatalf("after replace: %q %d", tl.LastUserPrompt(), len(tl.Items()))
	}
}

func TestTailRingBounded(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	var b strings.Builder
	for i := 0; i < 100; i++ {
		b.WriteString(userText(fmt.Sprintf("prompt %d", i), nil))
	}
	writeFile(t, p, b.String())
	tl := NewTail(p)
	_, _ = tl.Update()
	items := tl.Items()
	if len(items) != RingSize || items[0].Text != "prompt 60" || items[RingSize-1].Text != "prompt 99" {
		t.Fatalf("ring: %d first=%q last=%q", len(items), items[0].Text, items[len(items)-1].Text)
	}
}

func TestStripTags(t *testing.T) {
	cases := map[string]string{
		"hello <system-reminder>x\ny</system-reminder> world": "hello  world",
		"a < b and c > d":   "a < b and c > d",
		"<b>bold</b> stays": "<b>bold</b> stays",
		"<user-prompt-submit-hook>hook out</user-prompt-submit-hook>ok": "ok",
		"keep <local-command-stdout>unterminated":                       "keep ",
		"<artifact-content-by-others/> after":                           " after",
	}
	for in, want := range cases {
		if got := StripTags(in); got != want {
			t.Errorf("StripTags(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPromptTextSlashCommand(t *testing.T) {
	msg, _ := json.Marshal(map[string]any{"content": "<command-name>/review</command-name><command-args>PR 12</command-args>"})
	got, ok := promptText(msg)
	if !ok || got != "/review PR 12" {
		t.Fatalf("got %q %v", got, ok)
	}
}

func TestFindTranscript(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "projects", "-home-u-proj")
	_ = os.MkdirAll(filepath.Join(dir, "sid-1", "subagents"), 0o755)
	writeFile(t, filepath.Join(dir, "sid-1.jsonl"), "")
	writeFile(t, filepath.Join(dir, "sid-1", "subagents", "agent.jsonl"), "")
	if got := FindTranscript(root, "sid-1"); got != filepath.Join(dir, "sid-1.jsonl") {
		t.Fatalf("got %q", got)
	}
	if got := FindTranscript(root, "missing"); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := FindTranscript(root, "*"); got != "" {
		t.Fatalf("glob injection: %q", got)
	}
}
