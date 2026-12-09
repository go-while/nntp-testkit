package testkit

import (
	"errors"
	"fmt"
	"net"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// skipTB records Skip, Skipf, SkipNow and Fatalf instead of acting on them and ends the
// calling goroutine, like fatalTB; run calls fn on its own goroutine and returns "skip: ..." or
// "fatal: ..." ("" when fn returned). It also keeps Logf lines and counts Helper calls.
type skipTB struct {
	testing.TB
	msg     string
	own     bool     // keep the cleanups registered through it in fns instead of passing them on
	fns     []func() // with own: the kept cleanups
	logs    []string // every Logf line (also passed on to the test log)
	helpers int      // how often Helper was called
}

// Logf keeps the line in logs and passes it on to the test log.
func (s *skipTB) Logf(format string, args ...any) {
	s.logs = append(s.logs, fmt.Sprintf(format, args...))
	s.TB.Logf(format, args...)
}

// Cleanup passes f on to the test, or with own keeps it for runCleanups.
func (s *skipTB) Cleanup(f func()) {
	if !s.own {
		s.TB.Cleanup(f)
		return
	}
	s.fns = append(s.fns, f)
}

// runCleanups runs the kept cleanups last-in first-out, as testing does, once.
func (s *skipTB) runCleanups() {
	for i := len(s.fns) - 1; i >= 0; i-- {
		s.fns[i]()
	}
	s.fns = nil
}

func (s *skipTB) Helper() { s.helpers++ }
func (s *skipTB) Skipf(format string, args ...any) {
	s.msg = "skip: " + fmt.Sprintf(format, args...)
	runtime.Goexit()
}
func (s *skipTB) Skip(args ...any) {
	s.msg = "skip: " + fmt.Sprint(args...)
	runtime.Goexit()
}
func (s *skipTB) SkipNow() {
	s.msg = "skip"
	runtime.Goexit()
}
func (s *skipTB) Fatalf(format string, args ...any) {
	s.msg = "fatal: " + fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (s *skipTB) run(fn func(tb testing.TB)) string {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(s)
	}()
	<-done
	return s.msg
}

// testNetHost is an address of RFC 5737's TEST-NET-1, which no host owns: binding it fails
// with "cannot assign requested address" unless the system allows binding foreign addresses.
const testNetHost = "192.0.2.1"

// skipIfOwned skips the test unless binding testNetHost fails here with the "no such local
// address" error the helpers turn into a skip: some systems can bind it after all (Linux with
// net.ipv4.ip_nonlocal_bind=1, some containers), others may fail in another way.
func skipIfOwned(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(testNetHost, "0"))
	if err == nil {
		_ = l.Close()
		t.Skipf("this system can bind %s", testNetHost)
	}
	if !unavailable(err) {
		t.Skipf("binding %s fails here in another way: %v", testNetHost, err)
	}
}

// TestFreePortOn takes a port on each loopback form and listens on it. 127.0.0.2 needs an alias
// on macOS and ::1 needs IPv6: where the system lacks them FreePortOn skips that case. Another
// process may take the port between FreePortOn and the listen, so "address in use" is retried
// with a new port a few times before it counts.
func TestFreePortOn(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1", "127.0.0.2", "::1"} {
		t.Run("host="+host, func(t *testing.T) {
			h := host
			if h == "" {
				h = "127.0.0.1"
			}
			var err error
			for range 3 {
				port := FreePortOn(t, host)
				if port <= 0 {
					t.Fatalf("FreePortOn(%q) = %d", host, port)
				}
				var l net.Listener
				if l, err = net.Listen("tcp", net.JoinHostPort(h, strconv.Itoa(port))); err == nil {
					_ = l.Close()
					return
				}
				if !errors.Is(err, syscall.EADDRINUSE) {
					break
				}
			}
			t.Fatalf("listen on a port from FreePortOn(%q): %v", host, err)
		})
	}
}

// TestFreePortOnUsesHost: on an address this system does not own FreePortOn skips the test. A
// FreePortOn that ignored host and listened on 127.0.0.1 would return a port instead.
func TestFreePortOnUsesHost(t *testing.T) {
	skipIfOwned(t)
	s := &skipTB{TB: t}
	msg := s.run(func(tb testing.TB) { FreePortOn(tb, testNetHost) })
	want := "skip: free port: " + testNetHost + " cannot be bound here"
	if !strings.HasPrefix(msg, want) {
		t.Errorf("FreePortOn(%s) ended with %q, want a skip starting %q", testNetHost, msg, want)
	}
}

// TestFreePortOnNotIP: a name, an address with a zone or a port, and the unspecified addresses
// are no host for FreePortOn.
func TestFreePortOnNotIP(t *testing.T) {
	for host, want := range map[string]string{
		"localhost":      "is not an IP address",
		"fe80::1%lo0":    "is not an IP address",
		"127.0.0.1:119":  "is not an IP address",
		"0.0.0.0":        "is the unspecified address",
		"::":             "is the unspecified address",
		"::ffff:0.0.0.0": "is the unspecified address",
	} {
		f := &fatalTB{TB: t}
		msg := f.run(func(tb testing.TB) { FreePortOn(tb, host) })
		if want = strconv.Quote(host) + " " + want; !strings.Contains(msg, want) {
			t.Errorf("FreePortOn(%q) failed with %q, want it to say %q", host, msg, want)
		}
	}
}
