//go:build unix

package testkit

import (
	"errors"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// cleanupTB keeps the cleanups registered through it so the test can run them when it wants.
type cleanupTB struct {
	testing.TB
	fns []func()
}

func (c *cleanupTB) Cleanup(f func()) { c.fns = append(c.fns, f) }

// runCleanups runs the kept cleanups last-in first-out, as testing does, once.
func (c *cleanupTB) runCleanups() {
	for i := len(c.fns) - 1; i >= 0; i-- {
		c.fns[i]()
	}
	c.fns = nil
}

// noSkipTB fails the test where a helper would skip it: for cases where skipping would hide a
// broken helper. It runs on the test goroutine.
type noSkipTB struct{ testing.TB }

func (n noSkipTB) Skip(args ...any) {
	n.Helper()
	n.Fatal(append([]any{"would skip:"}, args...)...)
}
func (n noSkipTB) Skipf(format string, args ...any) {
	n.Helper()
	n.Fatalf("would skip: "+format, args...)
}
func (n noSkipTB) SkipNow() {
	n.Helper()
	n.Fatal("would skip")
}

// addrHelpers are the two helpers that take a host and hold a socket.
var addrHelpers = map[string]func(testing.TB, string) string{
	"DeadAddr":      DeadAddr,
	"BlackholeAddr": BlackholeAddr,
}

// hostOf returns the host the helpers use for host ("" is 127.0.0.1).
func hostOf(host string) string {
	if host == "" {
		return "127.0.0.1"
	}
	return host
}

// TestDeadAddr: a connect to the address is refused, and nobody can listen on it while the
// test holds it.
func TestDeadAddr(t *testing.T) {
	for _, host := range []string{"", "::1"} {
		t.Run("host="+host, func(t *testing.T) {
			addr := DeadAddr(t, host)
			if h, _, err := net.SplitHostPort(addr); err != nil || h != hostOf(host) {
				t.Fatalf("DeadAddr(%q) = %q, want an address of %s", host, addr, hostOf(host))
			}
			c, err := net.DialTimeout("tcp", addr, 5*time.Second)
			if err == nil {
				_ = c.Close()
				t.Fatalf("a dial to %s connected", addr)
			}
			if !errors.Is(err, syscall.ECONNREFUSED) {
				t.Fatalf("dial %s: %v, want connection refused", addr, err)
			}
			if l, err := net.Listen("tcp", addr); err == nil {
				_ = l.Close()
				t.Errorf("a listener took %s while DeadAddr held it", addr)
			}
		})
	}
}

// TestBoundSocketCleanup: the cleanup of the socket behind DeadAddr and BlackholeAddr closes it.
// After the cleanup the descriptor must be closed, or (when the process opened something new
// with the same number) no longer the socket bound to that port. The check reads the descriptor,
// not the port, so another process taking the freed port cannot make it fail.
func TestBoundSocketCleanup(t *testing.T) {
	c := &cleanupTB{TB: t}
	defer c.runCleanups()
	fd, _ := boundSocket(c, "test", "")
	port := socketPort(t, "test", fd)
	c.runCleanups()
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		return // closed (EBADF), or the number now names something that is no socket
	}
	var got int
	switch a := sa.(type) {
	case *syscall.SockaddrInet4:
		got = a.Port
	case *syscall.SockaddrInet6:
		got = a.Port
	}
	if got == port {
		t.Errorf("after the cleanup descriptor %d is still the socket bound to port %d", fd, port)
	}
}

// TestDeadAddrUsesHost: on an address this system does not own, DeadAddr and BlackholeAddr skip
// the test instead of returning an address of another host.
func TestDeadAddrUsesHost(t *testing.T) {
	skipIfOwned(t)
	for name, fn := range addrHelpers {
		s := &skipTB{TB: t}
		msg := s.run(func(tb testing.TB) { fn(tb, testNetHost) })
		if !strings.HasPrefix(msg, "skip: ") ||
			!strings.Contains(msg, testNetHost+" cannot be bound here") {
			t.Errorf("%s(%s) ended with %q, want a skip saying it cannot be bound", name, testNetHost, msg)
		}
	}
}

// TestBlackholeAddr: a connect to the address neither connects nor is refused; only the
// caller's timeout ends it. On Linux, where a full accept queue drops new connects, the IPv4
// case must not skip: a skip there would hide a broken helper.
func TestBlackholeAddr(t *testing.T) {
	for _, host := range []string{"", "::1"} {
		t.Run("host="+host, func(t *testing.T) {
			blackholeCase(t, host)
		})
	}
}

// TestBlackholeAddrShortDeadline: a tiny NNTP_TEST_DEADLINE does not cut the probes short. A
// probe that gave up after 1ns would "time out" with nothing in the queue, and the address
// would then accept the caller's connect.
func TestBlackholeAddrShortDeadline(t *testing.T) {
	t.Setenv(EnvDeadline, "1ns")
	blackholeCase(t, "")
}

// blackholeCase gets a BlackholeAddr of host and checks that a 300ms dial to it times out.
func blackholeCase(t *testing.T, host string) {
	t.Helper()
	var tb testing.TB = t
	if strictBlackhole(host) {
		tb = noSkipTB{t}
	}
	addr := BlackholeAddr(tb, host)
	if h, _, err := net.SplitHostPort(addr); err != nil || h != hostOf(host) {
		t.Fatalf("BlackholeAddr(%q) = %q, want an address of %s", host, addr, hostOf(host))
	}
	start := time.Now()
	c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err == nil {
		_ = c.Close()
		t.Fatalf("a dial to %s connected", addr)
	}
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("dial %s: %v, want a timeout", addr, err)
	}
	if d := time.Since(start); d < 250*time.Millisecond {
		t.Errorf("the dial ended after %v, before its 300ms timeout", d)
	}
}

// strictBlackhole reports whether BlackholeAddr must not skip for host: on Linux, IPv4 (127.0.0.1
// is always there), where a full accept queue drops new connects unless
// net.ipv4.tcp_abort_on_overflow asks for a reset instead.
func strictBlackhole(host string) bool {
	if runtime.GOOS != "linux" || host != "" {
		return false
	}
	b, err := os.ReadFile("/proc/sys/net/ipv4/tcp_abort_on_overflow")
	return err == nil && strings.TrimSpace(string(b)) == "0"
}

// TestAddrNotIP: DeadAddr and BlackholeAddr fail on a host that is no IP address or the
// unspecified address.
func TestAddrNotIP(t *testing.T) {
	for name, fn := range addrHelpers {
		for host, want := range map[string]string{
			"localhost": "is not an IP address",
			"0.0.0.0":   "is the unspecified address",
			"::":        "is the unspecified address",
		} {
			f := &fatalTB{TB: t}
			msg := f.run(func(tb testing.TB) { fn(tb, host) })
			if want = strconv.Quote(host) + " " + want; !strings.Contains(msg, want) {
				t.Errorf("%s(%q) failed with %q, want it to say %q", name, host, msg, want)
			}
		}
	}
}
