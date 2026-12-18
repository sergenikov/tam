// Package git reads the current branch from .git/HEAD without running git.
package git

import (
	"os"
	"path/filepath"
	"strings"
)

// Branch returns the branch checked out in the repository containing dir:
// the branch name, a 7-char commit for a detached HEAD, or "" if dir isn't in
// a git repository. Worktrees (".git" file with "gitdir:") are followed.
func Branch(dir string) string {
	if dir == "" {
		return ""
	}
	d := filepath.Clean(dir)
	for i := 0; i < 64; i++ {
		if b, ok := headIn(filepath.Join(d, ".git")); ok {
			return b
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
	return ""
}

func headIn(dotGit string) (string, bool) {
	st, err := os.Stat(dotGit)
	if err != nil {
		return "", false
	}
	gitDir := dotGit
	if !st.IsDir() {
		data, err := os.ReadFile(dotGit)
		if err != nil {
			return "", false
		}
		line := strings.TrimSpace(firstLine(string(data)))
		if !strings.HasPrefix(line, "gitdir:") {
			return "", false
		}
		gitDir = strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(filepath.Dir(dotGit), gitDir)
		}
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	return parseHead(string(data)), true
}

func parseHead(s string) string {
	s = strings.TrimSpace(firstLine(s))
	if ref, ok := strings.CutPrefix(s, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		return strings.TrimPrefix(ref, "refs/heads/")
	}
	if len(s) >= 7 {
		return s[:7]
	}
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
