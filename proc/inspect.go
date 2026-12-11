package proc

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The inspection functions read /proc to see what a process does: its children, CPU time,
// open descriptors, caught signals and peak memory. They take a pid, so they work for a
// Process (Pid), its workers (Children) and any other process. Linux only: elsewhere each one
// skips the test. A process that does not exist (any more) fails tb, except in Alive.

func linuxOnly(tb testing.TB) {
	tb.Helper()
	if runtime.GOOS != "linux" {
		tb.Skipf("process inspection reads /proc: Linux only, not %s", runtime.GOOS)
	}
}

// statFields returns the fields of /proc/<pid>/stat after the command name, which may hold
// blanks and parentheses: field 0 is the state, field 1 the parent pid.
func statFields(pid int) ([]string, error) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return nil, err
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return nil, fmt.Errorf("/proc/%d/stat has no command name: %q", pid, s)
	}
	return strings.Fields(s[i+1:]), nil
}

// statusField returns the value of line key in /proc/<pid>/status, trimmed.
func statusField(tb testing.TB, pid int, key string) string {
	tb.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		tb.Fatalf("process %d: %v", pid, err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, key+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	tb.Fatalf("process %d: no %s in /proc/%d/status", pid, key, pid)
	return ""
}

// Children returns the pids of the processes whose parent is pid (zombies included), in no
// set order; none gives an empty slice.
func Children(tb testing.TB, pid int) []int {
	tb.Helper()
	linuxOnly(tb)
	if _, err := statFields(pid); err != nil {
		tb.Fatalf("children of %d: %v", pid, err)
	}
	ents, err := os.ReadDir("/proc")
	if err != nil {
		tb.Fatalf("children of %d: %v", pid, err)
	}
	want := strconv.Itoa(pid)
	var out []int
	for _, e := range ents {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if f, err := statFields(n); err == nil && len(f) > 1 && f[1] == want {
			out = append(out, n)
		}
	}
	return out
}

// Alive reports whether process pid exists and is not a zombie (exited, not yet reaped).
func Alive(tb testing.TB, pid int) bool {
	tb.Helper()
	linuxOnly(tb)
	f, err := statFields(pid)
	return err == nil && len(f) > 0 && f[0] != "Z" && f[0] != "X"
}

// CPUTicks returns the CPU time process pid has used, user and system, in clock ticks (usually
// 100 per second): compare two values to see whether a process spins while it should wait.
func CPUTicks(tb testing.TB, pid int) int64 {
	tb.Helper()
	linuxOnly(tb)
	f, err := statFields(pid)
	if err != nil {
		tb.Fatalf("process %d: %v", pid, err)
	}
	if len(f) < 13 {
		tb.Fatalf("process %d: short /proc/%d/stat: %q", pid, pid, f)
	}
	var sum int64
	for _, v := range f[11:13] { // utime and stime, fields 14 and 15 of proc(5)
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			tb.Fatalf("process %d: bad /proc/%d/stat field %q", pid, pid, v)
		}
		sum += n
	}
	return sum
}

// MaxFD returns the highest descriptor process pid has open, or -1 when it has none.
func MaxFD(tb testing.TB, pid int) int {
	tb.Helper()
	linuxOnly(tb)
	ents, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		tb.Fatalf("descriptors of %d: %v", pid, err)
	}
	top := -1
	for _, e := range ents {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > top {
			top = n
		}
	}
	return top
}

// SigCaught reports whether process pid has a handler installed for sig (SigCgt): not one it
// ignores or leaves at the default. sig must be 1 to 64.
func SigCaught(tb testing.TB, pid int, sig syscall.Signal) bool {
	tb.Helper()
	linuxOnly(tb)
	if sig < 1 || sig > 64 {
		tb.Fatalf("SigCaught: signal %d out of range 1-64", int(sig))
	}
	v := statusField(tb, pid, "SigCgt")
	mask, err := strconv.ParseUint(v, 16, 64)
	if err != nil {
		tb.Fatalf("process %d: bad SigCgt %q", pid, v)
	}
	return mask&(1<<(uint(sig)-1)) != 0
}

// PeakRSS returns the peak resident memory of process pid in KiB (VmHWM): read it after the
// work to see whether memory grew with the input.
func PeakRSS(tb testing.TB, pid int) int64 {
	tb.Helper()
	linuxOnly(tb)
	v := statusField(tb, pid, "VmHWM")
	n, err := strconv.ParseInt(strings.TrimSuffix(v, " kB"), 10, 64)
	if err != nil {
		tb.Fatalf("process %d: bad VmHWM %q", pid, v)
	}
	return n
}
