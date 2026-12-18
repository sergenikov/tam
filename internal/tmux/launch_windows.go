//go:build windows

package tmux

import "os/exec"

func setDetached(cmd *exec.Cmd) {}
