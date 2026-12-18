package git

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBranch(t *testing.T) {
	root := t.TempDir()

	repo := filepath.Join(root, "repo")
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/feat/auth\n")
	if got := Branch(repo); got != "feat/auth" {
		t.Errorf("branch = %q", got)
	}
	sub := filepath.Join(repo, "a", "b")
	_ = os.MkdirAll(sub, 0o755)
	if got := Branch(sub); got != "feat/auth" {
		t.Errorf("subdir branch = %q", got)
	}

	det := filepath.Join(root, "detached")
	write(t, filepath.Join(det, ".git", "HEAD"), "0123456789abcdef0123456789abcdef01234567\n")
	if got := Branch(det); got != "0123456" {
		t.Errorf("detached = %q", got)
	}

	// worktree: .git file pointing at <main>/.git/worktrees/wt (relative)
	write(t, filepath.Join(repo, ".git", "worktrees", "wt", "HEAD"), "ref: refs/heads/fix/upload\n")
	wt := filepath.Join(root, "wt")
	write(t, filepath.Join(wt, ".git"), "gitdir: ../repo/.git/worktrees/wt\n")
	if got := Branch(wt); got != "fix/upload" {
		t.Errorf("worktree = %q", got)
	}
	abs := filepath.Join(root, "wtabs")
	write(t, filepath.Join(abs, ".git"), "gitdir: "+filepath.Join(repo, ".git", "worktrees", "wt")+"\n")
	if got := Branch(abs); got != "fix/upload" {
		t.Errorf("abs worktree = %q", got)
	}

	if got := Branch(filepath.Join(root, "nogit")); got != "" {
		t.Errorf("no repo = %q", got)
	}
}
