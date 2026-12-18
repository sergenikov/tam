//go:build linux

package proc

import (
	"os"
	"testing"
)

func TestParseStatWeirdComm(t *testing.T) {
	data := []byte("4242 (my (odd) proc) S 100 4242 100 34833 4242 4194304 1 2 3 4 5 6 7 8 20 0 1 0 29710173 4066 6891 0\n")
	info, err := parseStat(data)
	if err != nil {
		t.Fatal(err)
	}
	if info.PID != 4242 || info.PPID != 100 || info.StartTicks != "29710173" || info.TTY != 34833 {
		t.Fatalf("got %+v", info)
	}
	if _, err := parseStat([]byte("garbage")); err == nil {
		t.Fatal("want error")
	}
}

func TestSameTTY(t *testing.T) {
	// /dev/pts/17 is major 136 minor 17 -> tty_nr 34833
	if !SameTTY(34833, 34833) {
		t.Fatal("pts/17 should match")
	}
	if SameTTY(34833, 34834) || SameTTY(0, 0) {
		t.Fatal("mismatch should not match")
	}
	// large minor: pts/300 -> minor 300, tty_nr = (300&0xff) | 136<<8 | (300&^0xff)<<12
	ttyNr := uint64(300&0xff) | 136<<8 | uint64(300&^0xff)<<12
	glibc := uint64(300&0xff) | (136&0xfff)<<8 | uint64(300&^0xff)<<12
	if !SameTTY(ttyNr, glibc) {
		t.Fatal("large minor should match")
	}
}

func TestSelfEnvironAndCmdline(t *testing.T) {
	t.Setenv("TAM_TEST_MARKER", "1")
	// Environ of /proc/self reflects the initial env, not Setenv; just check it parses.
	if _, err := Environ(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	args, err := Cmdline(os.Getpid())
	if err != nil || len(args) == 0 {
		t.Fatalf("cmdline: %v %v", args, err)
	}
	ids, ns := HostDomain()
	if len(ids) == 0 || ns == "" {
		t.Fatalf("host domain: %v %q", ids, ns)
	}
}
