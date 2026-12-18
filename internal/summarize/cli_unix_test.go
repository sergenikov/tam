//go:build !windows

package summarize

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCLITimeoutKillsProcessGroup(t *testing.T) {
	c, dir := setupFake(t, "hang")
	c.Timeout = 500 * time.Millisecond
	start := time.Now()
	_, err := c.Summarize(context.Background(), sampleInput())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timeout not enforced")
	}
	b, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	child, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(2 * time.Second)
	for {
		// The grandchild must be gone (killed with the process group).
		if err := syscall.Kill(child, 0); err != nil {
			break
		}
		if data, _ := os.ReadFile("/proc/" + strconv.Itoa(child) + "/stat"); strings.Contains(string(data), ") Z ") {
			break // zombie awaiting reaping by init
		}
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d still alive", child)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c.Spawned(0) {
		t.Fatal("spawned set should be empty")
	}
}
