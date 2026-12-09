package proc

import (
	"bufio"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	testkit "github.com/go-while/nntp-testkit"
)

// TestStartTCPExtraFiles hands echo-server a listening socket from testkit.ListenFree as fd 3:
// it greets on that address, also when Ulimit puts /bin/sh in between, and once it is stopped
// nothing accepts there any more, since proc closed the test's copy after the start.
func TestStartTCPExtraFiles(t *testing.T) {
	bin := buildEcho(t)
	for _, tc := range []struct {
		name   string
		ulimit []string
	}{{"plain", nil}, {"ulimit", []string{"-n 256"}}} {
		t.Run(tc.name, func(t *testing.T) {
			l, addr := testkit.ListenFree(t)
			f, err := l.File()
			if err != nil {
				t.Fatal(err)
			}
			_ = l.Close()
			p := StartTCP(t, Options{
				Path:       bin,
				Args:       []string{"-fd", "3"},
				ExtraFiles: []*os.File{f},
				Ulimit:     tc.ulimit,
			}, addr)
			c, err := net.DialTimeout("tcp", addr, 5*time.Second)
			if err != nil {
				t.Fatalf("dial %s: %v", addr, err)
			}
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			line, err := bufio.NewReader(c).ReadString('\n')
			_ = c.Close()
			if err != nil || !strings.HasPrefix(line, "200 proc-echo ready") {
				t.Fatalf("greeting on %s = %q, %v", addr, line, err)
			}
			p.Stop()
			if testkit.Listening(addr) {
				t.Errorf("%s still accepts after Stop: the test kept a copy of the socket", addr)
			}
		})
	}
}

// TestExtraFilesClosedOnEarlyFailure: a bad Ulimit entry fails the start before it is tried;
// the ExtraFiles are still closed when the test's cleanups run.
func TestExtraFilesClosedOnEarlyFailure(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	ftb := &fakeTB{TB: t}
	t.Cleanup(ftb.runCleanups)
	done := make(chan struct{})
	go func() {
		defer close(done)
		StartTCP(ftb, Options{Path: "/bin/true", Ulimit: []string{"-n=16"}, ExtraFiles: []*os.File{w}},
			"127.0.0.1:1")
	}()
	<-done
	ftb.runCleanups()
	if !ftb.Failed() {
		t.Fatal("a bad Ulimit entry did not fail the start")
	}
	if _, err := w.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("write to the ExtraFile after the cleanups: %v, want it closed", err)
	}
}

// TestExtraFilesSliceReused: proc keeps its own copy of the ExtraFiles slice, so a file the
// caller puts into its slice after the start is not closed by proc's cleanup.
func TestExtraFilesSliceReused(t *testing.T) {
	bin := buildEcho(t)
	l, addr := testkit.ListenFree(t)
	f, err := l.File()
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	files := []*os.File{f}
	ftb := &fakeTB{TB: t}
	t.Cleanup(ftb.runCleanups)
	done := make(chan struct{})
	go func() {
		defer close(done)
		StartTCP(ftb, Options{Path: bin, Args: []string{"-fd", "3"}, ExtraFiles: files}, addr)
	}()
	<-done
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()
	files[0] = w // the caller reuses its slice for the next phase
	ftb.runCleanups()
	if ftb.Failed() {
		t.Fatalf("the start failed: %q", ftb.fatals)
	}
	if _, err := w.Write([]byte("x")); err != nil {
		t.Errorf("proc's cleanup closed a file put into the caller's slice after the start: %v", err)
	}
}
