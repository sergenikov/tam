//go:build darwin

package proc

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// Supported reports whether process inspection works on this OS.
func Supported() bool { return true }

// Get reads kern.proc.pid.<pid> via sysctl.
func Get(pid int) (Info, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return Info{}, err
	}
	if kp.Proc.P_pid != int32(pid) {
		return Info{}, fmt.Errorf("proc: no such process %d", pid)
	}
	tv := kp.Proc.P_starttime
	info := Info{
		PID:       pid,
		PPID:      int(kp.Eproc.Ppid),
		StartTime: time.Unix(int64(tv.Sec), int64(tv.Usec)*1000),
	}
	// NODEV is -1.
	if kp.Eproc.Tdev != -1 {
		info.TTY = uint64(uint32(kp.Eproc.Tdev))
	}
	return info, nil
}

// procargs2 returns (exec path, argv, env) from kern.procargs2.
func procargs2(pid int) (string, []string, []string, error) {
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return "", nil, nil, err
	}
	return parseProcargs2(buf)
}

func parseProcargs2(buf []byte) (string, []string, []string, error) {
	if len(buf) < 4 {
		return "", nil, nil, fmt.Errorf("proc: short procargs2")
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	rest := buf[4:]
	i := bytes.IndexByte(rest, 0)
	if i < 0 {
		return "", nil, nil, fmt.Errorf("proc: malformed procargs2")
	}
	exe := string(rest[:i])
	rest = rest[i:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	var args, env []string
	for len(rest) > 0 {
		j := bytes.IndexByte(rest, 0)
		if j < 0 {
			j = len(rest)
		}
		s := string(rest[:j])
		if j < len(rest) {
			rest = rest[j+1:]
		} else {
			rest = nil
		}
		if len(args) < argc {
			args = append(args, s)
			continue
		}
		if s == "" {
			break
		}
		env = append(env, s)
	}
	return exe, args, env, nil
}

// Cmdline returns the process argv.
func Cmdline(pid int) ([]string, error) {
	_, args, _, err := procargs2(pid)
	return args, err
}

// Exe returns the executable path.
func Exe(pid int) (string, error) {
	exe, _, _, err := procargs2(pid)
	return exe, err
}

// Environ returns the process environment (same-user processes only).
func Environ(pid int) (map[string]string, error) {
	_, _, env, err := procargs2(pid)
	if err != nil {
		return nil, err
	}
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if i := bytes.IndexByte([]byte(kv), '='); i > 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m, nil
}

// Cwd isn't available without cgo (proc_pidinfo) on macOS.
func Cwd(pid int) (string, error) { return "", ErrUnsupported }

// List returns all pids.
func List() ([]int, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	pids := make([]int, 0, len(kps))
	for _, kp := range kps {
		pids = append(pids, int(kp.Proc.P_pid))
	}
	return pids, nil
}

// CommandsSupported reports whether Table and Cmdline work, which finding
// a session's running commands needs.
func CommandsSupported() bool { return true }

// Table reads the process table with one kern.proc.all sysctl. Session is
// the process group (wrappers lead their own group). Start is the start
// time in microseconds since the epoch.
func Table() ([]Proc, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]Proc, 0, len(kps))
	for _, kp := range kps {
		tv := kp.Proc.P_starttime
		st := time.Unix(int64(tv.Sec), int64(tv.Usec)*1000)
		p := Proc{
			PID:     int(kp.Proc.P_pid),
			PPID:    int(kp.Eproc.Ppid),
			Session: int(kp.Eproc.Pgid),
			Start:   uint64(tv.Sec)*1e6 + uint64(tv.Usec),
			Zombie:  kp.Proc.P_stat == 5, // SZOMB
		}
		if e := now.Sub(st); e > 0 {
			p.Elapsed = e
		}
		out = append(out, p)
	}
	return out, nil
}

// TTYDevice returns the device number of a tty path.
func TTYDevice(path string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return 0, err
	}
	return uint64(uint32(st.Rdev)), nil
}

// SameTTY compares a controlling-tty number from Get with a TTYDevice result.
func SameTTY(procTTY, devRdev uint64) bool {
	return procTTY != 0 && procTTY == devRdev
}

// HostDomain is not used on macOS (pidDomain is only written on Linux).
func HostDomain() (ids []string, pidNS string) { return nil, "" }

// startTicks is Linux-only.
func startTicks(pid int) (string, error) { return "", ErrUnsupported }
