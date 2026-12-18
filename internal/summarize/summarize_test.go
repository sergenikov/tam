package summarize

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergenikov/tam/internal/claudefs"
)

var update = flag.Bool("update", false, "rewrite golden files")

func sampleInput() Input {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return Input{
		Project:     "api-gateway",
		Branch:      "feat/auth",
		Status:      "busy",
		FirstPrompt: "Refactor the auth middleware to use the JWKS cache",
		Items: []claudefs.ActivityItem{
			{Kind: claudefs.UserPrompt, Text: "Refactor the auth middleware to use the JWKS cache", Time: t0},
			{Kind: claudefs.AssistantText, Text: "I'll start by reading the middleware.", Time: t0},
			{Kind: claudefs.ToolCall, Tool: "Read", Text: "/src/auth/middleware.go", Time: t0},
			{Kind: claudefs.ToolCall, Tool: "Edit", Text: "/src/auth/middleware.go", Time: t0},
			{Kind: claudefs.ToolCall, Tool: "Bash", Text: "go test ./auth/...", Time: t0},
			{Kind: claudefs.AssistantText, Text: "Tests pass; now updating the docs.", Time: t0},
		},
	}
}

func TestRenderGolden(t *testing.T) {
	got := sampleInput().Render()
	golden := filepath.Join("testdata", "input.golden")
	if *update {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if got != string(want) {
		t.Fatalf("render mismatch:\n--- got\n%s\n--- want\n%s", got, want)
	}
}

func TestRenderBounded(t *testing.T) {
	in := sampleInput()
	in.FirstPrompt = strings.Repeat("f", 5000)
	in.Items = nil
	for i := 0; i < 200; i++ {
		in.Items = append(in.Items,
			claudefs.ActivityItem{Kind: claudefs.UserPrompt, Text: strings.Repeat("u", 2000)},
			claudefs.ActivityItem{Kind: claudefs.AssistantText, Text: strings.Repeat("a", 2000)})
	}
	in.Items = append(in.Items, claudefs.ActivityItem{Kind: claudefs.ToolCall, Tool: "Bash", Text: "newest"})
	out := in.Render()
	if len(out) > MaxInputChars+1000 {
		t.Fatalf("render too long: %d", len(out))
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "[tool] Bash: newest") {
		t.Fatal("newest item must be kept last")
	}
	if strings.Contains(out, strings.Repeat("f", 1001)) || strings.Contains(out, strings.Repeat("u", 801)) || strings.Contains(out, strings.Repeat("a", 401)) {
		t.Fatal("per-item truncation not applied")
	}
}

func TestHashStable(t *testing.T) {
	a, b := sampleInput(), sampleInput()
	if a.Hash() != b.Hash() {
		t.Fatal("hash not deterministic")
	}
	b.Status = "idle"
	if a.Hash() == b.Hash() {
		t.Fatal("status change should change hash")
	}
}

func TestFallback(t *testing.T) {
	if r := Fallback("Named", "AI", "proj", "last"); r.Title != "Named" || r.Summary != "last" {
		t.Fatal(r)
	}
	if r := Fallback("", "AI title", "proj", ""); r.Title != "AI title" {
		t.Fatal(r)
	}
	if r := Fallback("", "", "proj", strings.Repeat("x", 500)); r.Title != "proj" || len([]rune(r.Summary)) > MaxSummaryRunes {
		t.Fatal(r)
	}
}

// --- fake claude ---

const fakeClaude = `#!/bin/sh
d="$TAM_FAKE_DIR"
printf '%s\n' "$@" > "$d/argv"
pwd > "$d/cwd"
cat > "$d/stdin"
case "$TAM_FAKE_MODE" in
ok) echo '{"type":"result","subtype":"success","is_error":false,"result":"{}","structured_output":{"title":"Fix flaky \u001b[31mupload test.","summary":"Running go test after editing upload_test.go."}}' ;;
resultonly) echo '{"type":"result","subtype":"success","is_error":false,"result":"{\"title\":\"From result\",\"summary\":\"s\"}"}' ;;
badjson) echo 'this is not json' ;;
empty) echo '{"type":"result","subtype":"success","is_error":false,"result":"","structured_output":{"title":"","summary":""}}' ;;
refusal) echo '{"type":"result","subtype":"success","is_error":false,"stop_reason":"refusal","result":""}' ;;
apierror) echo '{"type":"result","subtype":"error_during_execution","is_error":true,"result":"Not logged in"}' ;;
exit1) echo 'boom' >&2; exit 1 ;;
hang) sleep 30 & echo $! > "$d/child.pid"; wait ;;
esac
`

func setupFake(t *testing.T, mode string) (*CLI, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAM_FAKE_DIR", dir)
	t.Setenv("TAM_FAKE_MODE", mode)
	work := filepath.Join(dir, "summarizer-cwd")
	return NewCLI(bin, "haiku", 5*time.Second, work), dir
}

func TestCLIArgvStdinAndResult(t *testing.T) {
	c, dir := setupFake(t, "ok")
	r, err := c.Summarize(context.Background(), sampleInput())
	if err != nil {
		t.Fatal(err)
	}
	if r.Title != "Fix flaky upload test" || r.Summary != "Running go test after editing upload_test.go." {
		t.Fatalf("result %+v", r)
	}
	argv, _ := os.ReadFile(filepath.Join(dir, "argv"))
	want := strings.Join(c.Args(), "\n") + "\n"
	if string(argv) != want {
		t.Fatalf("argv:\n%s\nwant:\n%s", argv, want)
	}
	for _, f := range []string{"-p", "--no-session-persistence", "--disable-slash-commands", "--strict-mcp-config"} {
		if !strings.Contains(string(argv), f+"\n") {
			t.Errorf("missing %s", f)
		}
	}
	if strings.Contains(string(argv), "--bare") {
		t.Error("--bare must not be used")
	}
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if string(stdin) != sampleInput().Render() {
		t.Fatalf("stdin mismatch: %q", stdin)
	}
	cwd, _ := os.ReadFile(filepath.Join(dir, "cwd"))
	if got, _ := filepath.EvalSymlinks(strings.TrimSpace(string(cwd))); filepath.Base(got) != "summarizer-cwd" {
		t.Fatalf("cwd = %s", cwd)
	}
}

func TestCLIOutputVariants(t *testing.T) {
	cases := []struct {
		mode    string
		noSum   bool
		wantErr bool
		title   string
	}{
		{"resultonly", false, false, "From result"},
		{"badjson", false, true, ""},
		{"empty", true, true, ""},
		{"refusal", true, true, ""},
		{"apierror", false, true, ""},
		{"exit1", false, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			c, _ := setupFake(t, tc.mode)
			r, err := c.Summarize(context.Background(), sampleInput())
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if errors.Is(err, ErrNoSummary) != tc.noSum {
				t.Fatalf("no-summary = %v (err %v)", errors.Is(err, ErrNoSummary), err)
			}
			if r.Title != tc.title {
				t.Fatalf("title = %q", r.Title)
			}
		})
	}
}

// --- scheduler ---

type clock struct{ t time.Time }

func (c *clock) add(d time.Duration) time.Time { c.t = c.t.Add(d); return c.t }

func in(status string, n int) Input {
	x := Input{Project: "p", Status: status}
	for i := 0; i < n; i++ {
		x.Items = append(x.Items, claudefs.ActivityItem{Kind: claudefs.ToolCall, Tool: "Bash", Text: strconv.Itoa(i)})
	}
	return x
}

func TestSchedulerFirstSummaryAfterQuiet(t *testing.T) {
	s := NewScheduler(DefaultSchedConfig())
	c := &clock{t: time.Unix(1000, 0)}
	s.Observe("a", in("busy", 1), c.t, 1)
	if len(s.Next(c.add(4*time.Second))) != 0 {
		t.Fatal("too early")
	}
	jobs := s.Next(c.add(time.Second))
	if len(jobs) != 1 || jobs[0].Key != "a" {
		t.Fatalf("jobs = %v", jobs)
	}
	s.Done("a", jobs[0].Hash, c.t, nil)
	// Unchanged input is never re-sent, even much later.
	if len(s.Next(c.add(time.Hour))) != 0 {
		t.Fatal("hash dedupe failed")
	}
}

func TestSchedulerDebounceAndMinInterval(t *testing.T) {
	s := NewScheduler(DefaultSchedConfig())
	c := &clock{t: time.Unix(1000, 0)}
	s.Seed("a", "old", c.t)
	// One new item, then quiet: needs MinInterval since last summary.
	s.Observe("a", in("busy", 1), c.add(time.Second), 1)
	if len(s.Next(c.add(25*time.Second))) != 0 {
		t.Fatal("1 item + quiet before min interval should wait")
	}
	if len(s.Next(c.add(70*time.Second))) != 1 { // 96s since last summary, quiet 95s
		t.Fatal("min interval elapsed + quiet should run")
	}
	s.Done("a", in("busy", 1).Hash(), c.t, nil)

	// 3+ new items then 20s quiet: runs before MinInterval.
	s.Observe("a", in("busy", 4), c.add(time.Second), 3)
	if len(s.Next(c.add(10*time.Second))) != 0 {
		t.Fatal("not quiet yet")
	}
	if len(s.Next(c.add(10*time.Second))) != 1 {
		t.Fatal("settled activity should run")
	}
	s.Done("a", in("busy", 4).Hash(), c.t, nil)
}

func TestSchedulerMaxWait(t *testing.T) {
	s := NewScheduler(DefaultSchedConfig())
	c := &clock{t: time.Unix(1000, 0)}
	s.Seed("a", "old", c.t)
	// Activity every 5s never settles; max-wait still refreshes at 120s.
	n := 0
	ran := false
	for i := 0; i < 30; i++ {
		n++
		s.Observe("a", in("busy", n), c.add(5*time.Second), 1)
		if jobs := s.Next(c.t); len(jobs) > 0 {
			if c.t.Sub(time.Unix(1000, 0)) < 120*time.Second {
				t.Fatalf("ran too early at %v", c.t.Sub(time.Unix(1000, 0)))
			}
			ran = true
			break
		}
	}
	if !ran {
		t.Fatal("max wait never triggered")
	}
}

func TestSchedulerStatusTrigger(t *testing.T) {
	s := NewScheduler(DefaultSchedConfig())
	c := &clock{t: time.Unix(1000, 0)}
	s.Seed("a", "old", c.t)
	s.Observe("a", in("busy", 1), c.add(time.Second), 1)
	if len(s.Next(c.add(time.Second))) != 0 {
		t.Fatal("too early")
	}
	s.Observe("a", in("waiting", 1), c.add(time.Second), 0)
	if len(s.Next(c.t)) != 1 {
		t.Fatal("waiting should trigger immediately")
	}
}

func TestSchedulerConcurrencyAndPriority(t *testing.T) {
	cfg := DefaultSchedConfig()
	cfg.Concurrency = 2
	s := NewScheduler(cfg)
	c := &clock{t: time.Unix(1000, 0)}
	for _, k := range []string{"a", "b", "c", "d"} {
		st := "busy"
		if k == "d" {
			st = "waiting"
		}
		s.Observe(k, in(st, 1), c.t, 1)
	}
	s.SetVisible(map[string]bool{"c": true})
	jobs := s.Next(c.add(10 * time.Second))
	if len(jobs) != 2 || jobs[0].Key != "d" || jobs[1].Key != "c" {
		t.Fatalf("jobs = %+v", jobs)
	}
	if len(s.Next(c.t)) != 0 {
		t.Fatal("concurrency exceeded")
	}
	s.Done("d", jobs[0].Hash, c.t, nil)
	if j := s.Next(c.t); len(j) != 1 {
		t.Fatalf("expected one freed slot, got %v", j)
	}
}

func TestSchedulerBackoffAndNoSummary(t *testing.T) {
	s := NewScheduler(DefaultSchedConfig())
	c := &clock{t: time.Unix(1000, 0)}
	s.Observe("a", in("busy", 1), c.t, 1)
	j := s.Next(c.add(10 * time.Second))
	s.Done("a", j[0].Hash, c.t, errors.New("boom"))
	if err, _ := s.LastError("a"); err == nil {
		t.Fatal("error not recorded")
	}
	if len(s.Next(c.add(29*time.Second))) != 0 {
		t.Fatal("backoff 30s not honored")
	}
	j = s.Next(c.add(time.Second))
	if len(j) != 1 {
		t.Fatal("retry after 30s")
	}
	s.Done("a", j[0].Hash, c.t, errors.New("boom"))
	if len(s.Next(c.add(59*time.Second))) != 0 {
		t.Fatal("second backoff should be 60s")
	}
	j = s.Next(c.add(time.Second))
	if len(j) != 1 {
		t.Fatal("retry after 60s")
	}
	// Backoff is capped at 10 minutes.
	for i := 0; i < 10; i++ {
		s.Done("a", j[0].Hash, c.t, errors.New("boom"))
		j = s.Next(c.add(10 * time.Minute))
		if len(j) != 1 {
			t.Fatalf("cap exceeded at failure %d", i)
		}
	}
	// No-summary: not retried until input changes.
	s.Done("a", j[0].Hash, c.t, ErrNoSummary)
	if len(s.Next(c.add(time.Hour))) != 0 {
		t.Fatal("no-summary must not retry with same input")
	}
	s.Observe("a", in("busy", 5), c.t, 4)
	if len(s.Next(c.add(time.Minute))) != 1 {
		t.Fatal("changed input should run")
	}
}

func TestSchedulerForce(t *testing.T) {
	s := NewScheduler(DefaultSchedConfig())
	c := &clock{t: time.Unix(1000, 0)}
	s.Observe("a", in("busy", 1), c.t, 1)
	j := s.Next(c.add(10 * time.Second))
	s.Done("a", j[0].Hash, c.t, nil)
	s.Force("a")
	if len(s.Next(c.t)) != 1 {
		t.Fatal("force should bypass dedupe")
	}
}

type fakeSum struct {
	mu      sync.Mutex
	cur     int32
	max     int32
	calls   int32
	release chan struct{}
}

func (f *fakeSum) Summarize(ctx context.Context, in Input) (Result, error) {
	n := atomic.AddInt32(&f.cur, 1)
	f.mu.Lock()
	if n > f.max {
		f.max = n
	}
	f.mu.Unlock()
	atomic.AddInt32(&f.calls, 1)
	<-f.release
	atomic.AddInt32(&f.cur, -1)
	return Result{Title: "t", Summary: in.Project}, nil
}

func TestPoolRespectsSchedulerConcurrency(t *testing.T) {
	cfg := DefaultSchedConfig()
	cfg.Concurrency = 1
	s := NewScheduler(cfg)
	fs := &fakeSum{release: make(chan struct{})}
	p := NewPool(fs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := time.Unix(1000, 0)
	for _, k := range []string{"a", "b", "c"} {
		s.Observe(k, Input{Project: k, Status: "busy"}, now, 1)
	}
	now = now.Add(10 * time.Second)
	done := 0
	for _, j := range s.Next(now) {
		p.Start(ctx, j)
	}
	for done < 3 {
		fs.release <- struct{}{}
		r := <-p.Results()
		s.Done(r.Job.Key, r.Job.Hash, now, r.Err)
		done++
		for _, j := range s.Next(now) {
			p.Start(ctx, j)
		}
	}
	if fs.max != 1 || fs.calls != 3 {
		t.Fatalf("max concurrent = %d, calls = %d", fs.max, fs.calls)
	}
}

// --- cache ---

func TestCacheSaveMergePrune(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "summaries.json")
	now := time.Unix(1_800_000_000, 0)

	a := LoadCache(p)
	a.Put("s1", CacheEntry{Title: "A1", Hash: "h1", At: now, Seen: now})
	a.Put("old", CacheEntry{Title: "old", At: now.Add(-8 * 24 * time.Hour), Seen: now.Add(-8 * 24 * time.Hour)})
	if err := a.Save(now); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode())
	}

	// A second instance writes a newer s1 and a new s2.
	b := LoadCache(p)
	if _, ok := b.Get("old"); ok {
		t.Fatal("stale entry should be pruned")
	}
	b.Put("s1", CacheEntry{Title: "B1", Hash: "h2", At: now.Add(time.Minute), Seen: now})
	b.Put("s2", CacheEntry{Title: "B2", At: now, Seen: now})
	_ = b.Save(now)

	// First instance saves its own s3; merge keeps the newer s1 and s2.
	a.Put("s3", CacheEntry{Title: "A3", At: now, Seen: now})
	if err := a.Save(now); err != nil {
		t.Fatal(err)
	}
	c := LoadCache(p)
	if e, _ := c.Get("s1"); e.Title != "B1" {
		t.Fatalf("s1 = %+v", e)
	}
	for _, k := range []string{"s2", "s3"} {
		if _, ok := c.Get(k); !ok {
			t.Fatalf("%s missing after merge", k)
		}
	}
	// Corrupt file → empty cache, no panic.
	_ = os.WriteFile(p, []byte("{nope"), 0o600)
	if _, ok := LoadCache(p).Get("s1"); ok {
		t.Fatal("corrupt cache should load empty")
	}
}
