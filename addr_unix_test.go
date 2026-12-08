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

// strictDeadAddr reports whether deadAddrFor checks DeadAddr's skips for host: IPv4 loopback on
// the systems the kit runs on, where a connect to a bound socket that does not listen is refused
// unless the host gets in the way (a firewall that drops resets). There a skip for "answered" or
// for a check dial cut short would hide a broken helper; deadAddrFor fails on those and on any
// other skip, and skips only for a check dial that waited its 2 s without an answer or failed in
// another way.
func strictDeadAddr(host string) bool {
	switch runtime.GOOS {
	case "linux", "freebsd", "darwin":
		return host == ""
	}
	return false
}

// deadLate is how long a "no answer" skip of DeadAddr must have taken to count as the host (a
// firewall that drops resets): its check dial waits deadProbe (2 s), so a quicker one was cut
// short.
const deadLate = 1500 * time.Millisecond

// deadAddrFor is DeadAddr(t, host). Where strictDeadAddr holds, a skip that shows a broken
// helper fails the test: the check dial answered, or it gave up on "no answer" before it could
// have waited its 2 s. A dial that waited and got no answer (a firewall that drops resets on
// loopback) or failed in another way is the host, and skips.
func deadAddrFor(t *testing.T, host string) string {
	t.Helper()
	if !strictDeadAddr(host) {
		return DeadAddr(t, host)
	}
	s := &skipTB{TB: t}
	var addr string
	start := time.Now()
	msg := s.run(func(tb testing.TB) { addr = DeadAddr(tb, host) })
	took := time.Since(start)
	switch {
	case msg == "":
		return addr
	case strings.Contains(msg, deadAnswered):
		t.Fatalf("DeadAddr(%q) on %s: %s", host, runtime.GOOS, msg)
	case strings.Contains(msg, deadNoAnswer) && took < deadLate:
		t.Fatalf("DeadAddr(%q) on %s gave up after %v, before its check dial could wait %v: %s",
			host, runtime.GOOS, took, deadProbe, msg)
	case strings.Contains(msg, deadNoAnswer), strings.Contains(msg, deadFailed):
		t.Skipf("DeadAddr(%q): the host got in the way: %s", host, msg)
	default:
		t.Fatalf("DeadAddr(%q) on %s: %s", host, runtime.GOOS, msg)
	}
	return ""
}

// TestDeadAddr: a connect to the address is refused, and nobody can listen on it while the
// test holds it.
func TestDeadAddr(t *testing.T) {
	for _, host := range []string{"", "::1"} {
		t.Run("host="+host, func(t *testing.T) {
			addr := deadAddrFor(t, host)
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

// TestDeadAddrShortDeadline: a tiny NNTP_TEST_DEADLINE does not cut DeadAddr's check dial short.
// A dial that gave up after 1ns would never see the refusal, and DeadAddr would skip although
// it works.
func TestDeadAddrShortDeadline(t *testing.T) {
	t.Setenv(EnvDeadline, "1ns")
	addr := deadAddrFor(t, "")
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err == nil {
		_ = c.Close()
		t.Fatalf("a dial to %s connected", addr)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("dial %s: %v, want connection refused", addr, err)
	}
}

// TestDeadAddrWildcardListener: a wildcard listener on the port of a DeadAddr either cannot
// bind ("address in use", Linux) or binds next to it (FreeBSD: Go sets SO_REUSEADDR); either way
// a connect to the DeadAddr is still refused, as its doc says.
func TestDeadAddrWildcardListener(t *testing.T) {
	addr := deadAddrFor(t, "")
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", net.JoinHostPort("0.0.0.0", port))
	if errors.Is(err, syscall.EADDRINUSE) {
		t.Logf("%s: no wildcard listener on port %s next to DeadAddr: %v", runtime.GOOS, port, err)
		return
	}
	if err != nil {
		t.Fatalf("a wildcard listener on port %s: %v, want success or address in use", port, err)
	}
	defer func() { _ = l.Close() }()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err == nil {
		_ = c.Close()
		t.Fatalf("with a wildcard listener on port %s, a dial to %s connected", port, addr)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("with a wildcard listener on port %s, dial %s: %v, want connection refused",
			port, addr, err)
	}
	t.Logf("%s: a wildcard listener shares port %s; a dial to %s is still refused",
		runtime.GOOS, port, addr)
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

// blackholeTries is how often blackholeCase asks for an address where it must get one, so
// that a first probe delayed by load on one try does not leave the test without an address.
const blackholeTries = 3

// blackholeLate is how long a "none connected" skip must have taken to count as load: the
// first probe waits blackholeProbe (500 ms) before it times out, so a quicker one gave up early.
const blackholeLate = 400 * time.Millisecond

// blackholeCase gets a BlackholeAddr of host and checks that a 300ms dial to it times out.
// Where strictBlackhole holds, a skip that shows a broken helper fails the test: a probe refused
// or reset, no proof in 16 probes, or a "none connected" that came back before the first probe
// could have waited its 500 ms (a probe cut short, e.g. by NNTP_TEST_DEADLINE). A first probe
// that waited and timed out, or a probe that failed for want of a descriptor or port, is the
// host: if every try ends so, the test skips.
func blackholeCase(t *testing.T, host string) {
	t.Helper()
	var addr string
	if strictBlackhole(host) {
		var skips []string
		for range blackholeTries {
			s := &skipTB{TB: t, own: true}
			var got string
			start := time.Now()
			msg := s.run(func(tb testing.TB) { got = BlackholeAddr(tb, host) })
			took := time.Since(start)
			if msg == "" {
				t.Cleanup(s.runCleanups) // keep this try's socket and probes until the test ends
				addr = got
				break
			}
			s.runCleanups() // a skipped try frees its socket and probes before the next one
			switch {
			case strings.Contains(msg, blackholeNoneConnected) && took < blackholeLate:
				t.Fatalf("BlackholeAddr(%q) on Linux gave up after %v, before its first probe "+
					"could time out: %s", host, took, msg)
			case strings.Contains(msg, blackholeNoneConnected),
				strings.Contains(msg, blackholeDialFailed):
				skips = append(skips, msg)
			default:
				t.Fatalf("BlackholeAddr(%q) on Linux: %s", host, msg)
			}
		}
		if addr == "" {
			t.Skipf("BlackholeAddr(%q): the host got in the way in all %d tries (load?): %s",
				host, blackholeTries, strings.Join(skips, "; "))
		}
	} else {
		addr = BlackholeAddr(t, host)
	}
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
