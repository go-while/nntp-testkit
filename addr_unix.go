//go:build unix

package testkit

import (
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

// blackholeProbe is how long BlackholeAddr waits for one probe connect. It is fixed, not
// Deadline(): a probe cut short by a small NNTP_TEST_DEADLINE would prove nothing.
const blackholeProbe = 500 * time.Millisecond

// blackholeProbes is how many probe connects BlackholeAddr tries before it skips the test.
const blackholeProbes = 16

// blackholeTimeouts is how many probes in a row must time out, after one connected, before
// BlackholeAddr takes the queue as full.
const blackholeTimeouts = 2

// DeadAddr returns "host:port" where a connect is refused at once, for the error path of a
// client: the port is bound to a socket that never listens, so the kernel answers each connect
// with a reset, and no other socket can take the port until tb's cleanup closes it (a FreePort
// port, by contrast, is free again at once, and the test's own servers may get it). host is an
// IP address ("" is 127.0.0.1); where it cannot be bound here the test is skipped. Unix only:
// elsewhere the test is skipped.
func DeadAddr(tb testing.TB, host string) string {
	tb.Helper()
	fd, ip := boundSocket(tb, "dead address", host)
	return hostPort(ip, socketPort(tb, "dead address", fd))
}

// BlackholeAddr returns "host:port" where a connect hangs: nothing answers it, as with a host
// that is down or a firewall that drops packets, so only the client's own connect timeout ends
// it. The socket listens with a backlog of 0, never accepts, and BlackholeAddr fills its accept
// queue with probe connects (held until tb's cleanup): once at least one has connected and the
// next two in a row time out (500 ms each, so a call takes about a second), the queue is full
// and further connects hang. A probe that connects after a timeout shows the queue was not full
// yet and the count starts again. The test is skipped where this cannot be shown: a connect to
// the full queue is answered or refused (the BSDs answer from their SYN cache), the first probe
// times out with none connected, or 16 probes pass without the proof; and where host (an IP
// address, "" is 127.0.0.1) cannot be bound here. Unix only: elsewhere the test is skipped.
func BlackholeAddr(tb testing.TB, host string) string {
	tb.Helper()
	fd, ip := boundSocket(tb, "blackhole address", host)
	if err := syscall.Listen(fd, 0); err != nil {
		tb.Fatalf("blackhole address: listen: %v", err)
	}
	addr := hostPort(ip, socketPort(tb, "blackhole address", fd))
	connected, timeouts := 0, 0
	for range blackholeProbes {
		c, err := net.DialTimeout("tcp", addr, blackholeProbe)
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			if connected == 0 {
				tb.Skipf("blackhole address: the first connect to %s timed out with none connected, "+
					"so the queue cannot be shown full", addr)
			}
			timeouts++
			if timeouts == blackholeTimeouts {
				return addr
			}
			continue
		}
		if err != nil {
			tb.Skipf("blackhole address: a connect to a full accept queue fails here instead of "+
				"hanging: %v", err)
		}
		tb.Cleanup(func() { _ = c.Close() })
		connected++
		timeouts = 0
	}
	tb.Skipf("blackhole address: %d connects to %s gave no proof of a full queue (%d connected)",
		blackholeProbes, addr, connected)
	return ""
}

// boundSocket returns a TCP socket bound to port 0 of host, closed by tb's cleanup, and the
// address. Without SO_REUSEADDR no other socket can bind the same address and port while it
// is open. An address this system cannot bind skips the test; what is the caller's name for
// the messages.
func boundSocket(tb testing.TB, what, host string) (int, net.IP) {
	tb.Helper()
	ip := parseHost(tb, what, host)
	family := syscall.AF_INET6
	var sa syscall.Sockaddr
	if ip4 := ip.To4(); ip4 != nil {
		s := &syscall.SockaddrInet4{}
		copy(s.Addr[:], ip4)
		family, sa = syscall.AF_INET, s
	} else {
		s := &syscall.SockaddrInet6{}
		copy(s.Addr[:], ip.To16())
		sa = s
	}
	syscall.ForkLock.RLock() // a child started now must not inherit the socket
	fd, err := syscall.Socket(family, syscall.SOCK_STREAM, 0)
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		bindFailed(tb, what, ip, "socket", err)
	}
	tb.Cleanup(func() { _ = syscall.Close(fd) })
	if err := syscall.Bind(fd, sa); err != nil {
		bindFailed(tb, what, ip, "bind", err)
	}
	return fd, ip
}

// bindFailed skips the test when err says this system cannot bind ip, and fails tb otherwise.
func bindFailed(tb testing.TB, what string, ip net.IP, op string, err error) {
	tb.Helper()
	if unavailable(err) {
		tb.Skipf("%s: %s cannot be bound here: %s: %v", what, ip, op, err)
	}
	tb.Fatalf("%s: %s %s: %v", what, op, ip, err)
}

// socketPort returns the local port of the bound socket fd.
func socketPort(tb testing.TB, what string, fd int) int {
	tb.Helper()
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		tb.Fatalf("%s: getsockname: %v", what, err)
	}
	switch a := sa.(type) {
	case *syscall.SockaddrInet4:
		return a.Port
	case *syscall.SockaddrInet6:
		return a.Port
	}
	tb.Fatalf("%s: getsockname: unexpected address %T", what, sa)
	return 0
}
