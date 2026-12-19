//go:build !linux && !darwin && !windows

package proc

// Supported reports whether process inspection works on this OS.
func Supported() bool { return false }

// Get is unsupported on this OS.
func Get(pid int) (Info, error) { return Info{}, ErrUnsupported }

// Cmdline is unsupported on this OS.
func Cmdline(pid int) ([]string, error) { return nil, ErrUnsupported }

// Exe is unsupported on this OS.
func Exe(pid int) (string, error) { return "", ErrUnsupported }

// Environ is unsupported on this OS.
func Environ(pid int) (map[string]string, error) { return nil, ErrUnsupported }

// Cwd is unsupported on this OS.
func Cwd(pid int) (string, error) { return "", ErrUnsupported }

// List is unsupported on this OS.
func List() ([]int, error) { return nil, ErrUnsupported }

// TTYDevice is unsupported on this OS.
func TTYDevice(path string) (uint64, error) { return 0, ErrUnsupported }

// SameTTY is unsupported on this OS.
func SameTTY(procTTY, devRdev uint64) bool { return false }

// HostDomain is unsupported on this OS.
func HostDomain() (ids []string, pidNS string) { return nil, "" }

// startTicks is unsupported on this OS.
func startTicks(pid int) (string, error) { return "", ErrUnsupported }

// CommandsSupported is false on this OS.
func CommandsSupported() bool { return false }

// Table is unsupported on this OS.
func Table() ([]Proc, error) { return nil, ErrUnsupported }
