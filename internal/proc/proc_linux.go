//go:build linux

package proc

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Supported reports whether process inspection works on this OS.
func Supported() bool { return true }

// Get reads /proc/<pid>/stat and the /proc/<pid> directory's ctime.
func Get(pid int) (Info, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return Info{}, err
	}
	info, err := parseStat(data)
	if err != nil {
		return Info{}, err
	}
	var st syscall.Stat_t
	if err := syscall.Stat("/proc/"+strconv.Itoa(pid), &st); err == nil {
		info.StartTime = time.Unix(st.Ctim.Sec, st.Ctim.Nsec)
	}
	return info, nil
}

// startTicks returns /proc/<pid>/stat field 22 without other syscalls.
func startTicks(pid int) (string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	info, err := parseStat(data)
	return info.StartTicks, err
}

// parseStat parses /proc/<pid>/stat. The comm field (2) may contain spaces and
// parentheses, so fields are counted from the last ')'.
func parseStat(data []byte) (Info, error) {
	open := bytes.IndexByte(data, '(')
	end := bytes.LastIndexByte(data, ')')
	if open < 0 || end < open {
		return Info{}, fmt.Errorf("proc: malformed stat")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data[:open])))
	if err != nil {
		return Info{}, fmt.Errorf("proc: malformed stat pid: %w", err)
	}
	fields := strings.Fields(string(data[end+1:]))
	// fields[0] is field 3 (state); field N is fields[N-3].
	if len(fields) < 20 {
		return Info{}, fmt.Errorf("proc: short stat")
	}
	ppid, _ := strconv.Atoi(fields[4-3])
	ttyNr, _ := strconv.ParseInt(fields[7-3], 10, 64)
	return Info{
		PID:        pid,
		PPID:       ppid,
		TTY:        uint64(uint32(ttyNr)),
		StartTicks: fields[22-3],
	}, nil
}

// Cmdline returns the process argv.
func Cmdline(pid int) ([]string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return nil, err
	}
	data = bytes.TrimRight(data, "\x00")
	if len(data) == 0 {
		return nil, nil
	}
	return strings.Split(string(data), "\x00"), nil
}

// Exe returns the resolved executable path.
func Exe(pid int) (string, error) {
	return os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
}

// Environ returns the process environment (same-user processes only).
func Environ(pid int) (map[string]string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return nil, err
	}
	return ParseEnviron(data), nil
}

// Cwd returns the process working directory.
func Cwd(pid int) (string, error) {
	return os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
}

// List returns all pids.
func List() ([]int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	pids := make([]int, 0, len(entries))
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

// TTYDevice returns the device number of a tty path such as /dev/pts/3.
func TTYDevice(path string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return 0, err
	}
	return st.Rdev, nil
}

// SameTTY compares a controlling-tty number from Get with a TTYDevice result.
// /proc's tty_nr and stat's st_rdev use different encodings for large
// numbers, so compare major/minor.
func SameTTY(procTTY, devRdev uint64) bool {
	if procTTY == 0 || devRdev == 0 {
		return false
	}
	pMaj := uint32((procTTY >> 8) & 0xfff)
	pMin := uint32((procTTY & 0xff) | ((procTTY >> 12) & 0xfff00))
	return pMaj == unix.Major(devRdev) && pMin == unix.Minor(devRdev)
}

// HostDomain returns this host's identifiers for matching a session file's
// pidDomain ("linux:<machine-id>:pid:[<ns>]").
func HostDomain() (ids []string, pidNS string) {
	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id", "/proc/sys/kernel/random/boot_id"} {
		if b, err := os.ReadFile(p); err == nil {
			s := strings.TrimSpace(string(b))
			if s != "" {
				ids = append(ids, s, strings.ReplaceAll(s, "-", ""))
			}
		}
	}
	pidNS, _ = os.Readlink("/proc/self/ns/pid")
	return ids, filepath.Base(pidNS)
}
