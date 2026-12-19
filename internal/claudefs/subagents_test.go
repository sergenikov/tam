package claudefs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Synthetic fixtures only.

func TestParseSessionFilePairingFields(t *testing.T) {
	for _, c := range []struct {
		json              string
		job, parked       string
		spare             bool
		describeForErrors string
	}{
		{`{"pid":1,"kind":"bg","jobId":"0a1b2c3d","spare":true}`, "0a1b2c3d", "", true, "bg spare"},
		{`{"pid":1,"kind":"interactive","parkedJobId":"deadbeef"}`, "", "deadbeef", false, "parked interactive"},
		// Job ids that aren't 8 lowercase hex digits are treated as absent.
		{`{"pid":1,"jobId":"DEADBEEF","parkedJobId":"xyz"}`, "", "", false, "non-hex"},
		{`{"pid":1,"jobId":"0a1b2c3d4","parkedJobId":"0a1b2c3"}`, "", "", false, "wrong length"},
		// Wrong types are ignored.
		{`{"pid":1,"jobId":12345678,"parkedJobId":["a"],"spare":"true"}`, "", "", false, "wrong types"},
	} {
		sf, err := ParseSessionFile([]byte(c.json))
		if err != nil {
			t.Fatalf("%s: %v", c.describeForErrors, err)
		}
		if sf.JobID != c.job || sf.ParkedJobID != c.parked || sf.Spare != c.spare {
			t.Errorf("%s: got job %q parked %q spare %v", c.describeForErrors, sf.JobID, sf.ParkedJobID, sf.Spare)
		}
	}
}

func writeAt(t *testing.T, p, data string, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
}

func TestListSubagents(t *testing.T) {
	root := t.TempDir()
	projects := filepath.Join(root, "projects")
	parentDir := filepath.Join(projects, "-w-p", "parent", "subagents")
	forkDir := filepath.Join(projects, "-w-p", "fork", "subagents")
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

	// A running agent, a finished depth-2 agent, a meta without jsonl, a
	// non-hex id, a forked-skill file, a model-calls dir and malformed JSON.
	writeAt(t, filepath.Join(parentDir, "agent-a1.meta.json"),
		`{"agentType":"general-purpose","description":"Review the spec","spawnDepth":1,"requestShape":"background","model":"opus","futureField":1}`, t0)
	writeAt(t, filepath.Join(parentDir, "agent-a1.jsonl"), "{}\n", t0.Add(time.Minute))
	writeAt(t, filepath.Join(parentDir, "agent-b2.meta.json"),
		`{"agentType":"Explore","name":"code-review","spawnDepth":7,"parentAgentId":"a1","finished":true,"requestShape":"foreground"}`, t0)
	writeAt(t, filepath.Join(parentDir, "agent-b2.jsonl"), "{}\n", t0)
	writeAt(t, filepath.Join(parentDir, "agent-c3.meta.json"), `{"agentType":"x"}`, t0)
	writeAt(t, filepath.Join(parentDir, "agent-XYZ.meta.json"), `{"agentType":"x"}`, t0)
	writeAt(t, filepath.Join(parentDir, "agent-XYZ.jsonl"), "", t0)
	writeAt(t, filepath.Join(parentDir, "agent-a1.forked-skill.json"), `{}`, t0)
	writeAt(t, filepath.Join(parentDir, "agent-d4.meta.json"), `{broken`, t0)
	writeAt(t, filepath.Join(parentDir, "agent-d4.jsonl"), "", t0)
	if err := os.MkdirAll(filepath.Join(parentDir, "model-calls"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := ListSubagents(parentDir, projects)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a1" || got[1].ID != "b2" {
		t.Fatalf("got %+v", got)
	}
	a, b := got[0], got[1]
	if a.Type != "general-purpose" || a.Description != "Review the spec" || a.Depth != 1 || !a.Background ||
		a.Finished || a.Model != "opus" || !a.JSONLMod.Equal(t0.Add(time.Minute)) || !a.MetaMod.Equal(t0) {
		t.Errorf("a1 = %+v", a)
	}
	if b.Name != "code-review" || b.Depth != 2 || b.ParentID != "a1" || !b.Finished || b.Background {
		t.Errorf("b2 = %+v", b)
	}

	// A fork's symlinks are followed inside the projects root only.
	if err := os.MkdirAll(forkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"agent-a1.meta.json", "agent-a1.jsonl"} {
		if err := os.Symlink(filepath.Join(parentDir, n), filepath.Join(forkDir, n)); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
	}
	outside := filepath.Join(root, "elsewhere")
	writeAt(t, filepath.Join(outside, "agent-e5.meta.json"), `{"agentType":"x"}`, t0)
	writeAt(t, filepath.Join(outside, "agent-e5.jsonl"), "", t0)
	for _, n := range []string{"agent-e5.meta.json", "agent-e5.jsonl"} {
		_ = os.Symlink(filepath.Join(outside, n), filepath.Join(forkDir, n))
	}
	got, err = ListSubagents(forkDir, projects)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "a1" || got[0].Description != "Review the spec" {
		t.Fatalf("fork: %+v", got)
	}

	if _, err := ListSubagents(filepath.Join(projects, "nope", "subagents"), projects); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing dir: %v", err)
	}
	if SubagentsDir("/r/projects/-w/abc.jsonl") != filepath.FromSlash("/r/projects/-w/abc/subagents") {
		t.Fatal(SubagentsDir("/r/projects/-w/abc.jsonl"))
	}
}

func TestLastLineInterrupted(t *testing.T) {
	prev := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"working"}]}}` + "\n"
	for _, c := range []struct {
		name  string
		tail  string
		whole bool
		want  bool
	}{
		{"tool use, system flag", prev + `{"type":"user","interruptedBySystem":true,"message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}` + "\n", true, true},
		{"tool use, no flag", prev + `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}`, true, true},
		{"plain, string content", prev + `{"type":"user","message":{"role":"user","content":"[Request interrupted by user]"}}` + "\n\n", true, true},
		{"marker then more work", `{"type":"user","message":{"content":"[Request interrupted by user]"}}` + "\n" + prev, true, false},
		{"assistant last", prev, true, false},
		{"user prompt quoting the marker mid-text", prev + `{"type":"user","message":{"content":"why [Request interrupted by user]?"}}`, true, false},
		{"tool result last", prev + `{"type":"user","message":{"content":[{"type":"tool_result","content":"ok"}]}}`, true, false},
		{"partial line in a cut tail", `"text":"[Request interrupted by user]"}]}}`, false, false},
		{"marker after a cut", `cut line"}` + "\n" + `{"type":"user","message":{"content":"[Request interrupted by user]"}}`, false, true},
		{"garbage", "not json\n", true, false},
		{"empty", "", true, false},
	} {
		if got := LastLineInterrupted([]byte(c.tail), c.whole); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestReadSubagentMetaInterrupted(t *testing.T) {
	dir := t.TempDir()
	meta := filepath.Join(dir, "agent-abc123.meta.json")
	jsonl := filepath.Join(dir, "agent-abc123.jsonl")
	marker := `{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user for tool use]"}]}}` + "\n"
	big := `{"type":"assistant","message":{"content":"` + strings.Repeat("x", 20000) + `"}}` + "\n"
	write := func(m, j string) SubagentMeta {
		t.Helper()
		if err := os.WriteFile(meta, []byte(m), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(jsonl, []byte(j), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadSubagentMeta(meta, jsonl, "abc123")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if m := write(`{"agentType":"general-purpose"}`, big+marker); !m.Interrupted {
		t.Error("stopped agent (marker after a line longer than the tail) not detected")
	}
	if m := write(`{"agentType":"general-purpose"}`, marker+big); m.Interrupted {
		t.Error("agent that carried on after an interrupt counted as stopped")
	}
	if m := write(`{"agentType":"general-purpose","finished":true}`, marker); m.Interrupted || !m.Finished {
		t.Errorf("finished agent: %+v", m)
	}
}
