package tmux

import "os/exec"

// StartDetached starts argv without a shell, detached from tam: its own
// session on Unix, stdio on the null device, and not killed when tam exits.
// The returned channel delivers the process's exit (nil for status 0).
func StartDetached(argv []string) (<-chan error, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	// A terminal started from tam-inside-tmux must not inherit TMUX, or the
	// tmux attach it runs refuses to nest.
	cmd.Env = envWithoutTMUX()
	setDetached(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return done, nil
}
