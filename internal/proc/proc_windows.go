//go:build windows

package proc

import (
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Supported reports whether process inspection works on this OS.
func Supported() bool { return true }

// Get opens the process and reads its creation time and parent pid.
func Get(pid int) (Info, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return Info{}, err
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err == nil && code != 259 { // STILL_ACTIVE
		return Info{}, fmt.Errorf("proc: process %d exited", pid)
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return Info{}, err
	}
	info := Info{PID: pid, StartTime: time.Unix(0, creation.Nanoseconds())}
	info.PPID, _ = parentPID(pid)
	return info, nil
}

func parentPID(pid int) (int, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if int(e.ProcessID) == pid {
			return int(e.ParentProcessID), nil
		}
	}
	return 0, err
}

// Cmdline isn't read on Windows; liveness relies on the start-time window.
func Cmdline(pid int) ([]string, error) { return nil, ErrUnsupported }

// Exe returns the executable path.
func Exe(pid int) (string, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf[:n]), nil
}

// Environ isn't available on Windows.
func Environ(pid int) (map[string]string, error) { return nil, ErrUnsupported }

// Cwd isn't available on Windows.
func Cwd(pid int) (string, error) { return "", ErrUnsupported }

// List returns all pids.
func List() ([]int, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var pids []int
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		pids = append(pids, int(e.ProcessID))
	}
	return pids, nil
}

// TTYDevice is not meaningful on Windows.
func TTYDevice(path string) (uint64, error) { return 0, ErrUnsupported }

// SameTTY is not meaningful on Windows.
func SameTTY(procTTY, devRdev uint64) bool { return false }

// HostDomain is not used on Windows.
func HostDomain() (ids []string, pidNS string) { return nil, "" }

// startTicks is Linux-only.
func startTicks(pid int) (string, error) { return "", ErrUnsupported }

// CommandsSupported is false on Windows: another process's command line
// isn't read, so Claude Code's Bash wrapper can't be recognised.
func CommandsSupported() bool { return false }

// Table isn't implemented on Windows (commands aren't supported).
func Table() ([]Proc, error) { return nil, ErrUnsupported }
