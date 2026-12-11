package proc

import (
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"
)

// waitTrue polls cond for up to 10 s.
func waitTrue(t *testing.T, what string, cond func() bool) {
	t.Helper()
	limit := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(limit) {
			t.Fatalf("%s: not within 10s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestInspectSelf(t *testing.T) {
	me := os.Getpid()
	if !Alive(t, me) {
		t.Fatal("Alive is false for the test process")
	}
	if kb := PeakRSS(t, me); kb <= 0 {
		t.Fatalf("PeakRSS = %d", kb)
	}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if top := MaxFD(t, me); top < int(f.Fd()) {
		t.Fatalf("MaxFD = %d, below the open descriptor %d", top, f.Fd())
	}
	before := CPUTicks(t, me)
	waitTrue(t, "CPUTicks grows while the test spins", func() bool {
		for end := time.Now().Add(50 * time.Millisecond); time.Now().Before(end); {
		}
		return CPUTicks(t, me) > before
	})
}

func TestInspectChild(t *testing.T) {
	// The shell catches USR1, not USR2, and has one child.
	sh := exec.Command("/bin/sh", "-c", "trap 'exit 0' USR1; sleep 30 & wait")
	if err := sh.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sh.Process.Kill(); _ = sh.Wait() }()
	var kids []int
	waitTrue(t, "the shell's sleep child", func() bool {
		kids = Children(t, sh.Process.Pid)
		return len(kids) == 1
	})
	defer func() { _ = syscall.Kill(kids[0], syscall.SIGKILL) }()
	if !SigCaught(t, sh.Process.Pid, syscall.SIGUSR1) {
		t.Fatal("SigCaught(USR1) is false for a shell that traps it")
	}
	if SigCaught(t, sh.Process.Pid, syscall.SIGUSR2) {
		t.Fatal("SigCaught(USR2) is true for a shell that leaves it at the default")
	}

	// An exited child that is not waited for yet is a zombie: listed, but not Alive.
	z := exec.Command("/bin/true")
	if err := z.Start(); err != nil {
		t.Fatal(err)
	}
	pid := z.Process.Pid
	if !slices.Contains(Children(t, os.Getpid()), pid) {
		t.Fatalf("Children of the test process lack %d", pid)
	}
	waitTrue(t, "the exited child turns zombie", func() bool { return !Alive(t, pid) })
	if !slices.Contains(Children(t, os.Getpid()), pid) {
		t.Fatalf("Children of the test process lack the zombie %d", pid)
	}
	_ = z.Wait()
}
