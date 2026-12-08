//go:build unix

package testkit

import (
	"errors"
	"net"
	"strconv"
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

// deadProbe bounds DeadAddr's own check dial. It is fixed, not Deadline(): a refusal on a local
// address comes at once, and a dial cut short by a small NNTP_TEST_DEADLINE would skip a
// working DeadAddr.
const deadProbe = 2 * time.Second

// The reasons DeadAddr gives when its check dial is not refused, which the kit's own tests tell
// apart: deadAnswered (the connect succeeded: something listens) shows a broken helper;
// deadNoAnswer (no reply within deadProbe: a firewall that drops resets, or a dial cut short)
// and deadFailed (another error) come from the host.
const (
	deadAnswered = "was answered instead of refused"
	deadNoAnswer = "got no answer"
	deadFailed   = "failed instead of being refused"
)

// The reasons BlackholeAddr gives when it skips, which the kit's own tests tell apart:
// blackholeNoneConnected (the first probe timed out after its full 500 ms: load, or a system
// that queues nothing) and blackholeDialFailed (a probe failed in another way, such as no free
// descriptor or port) come from the host; blackholeNotHanging (a probe was refused or reset)
// and blackholeNoProof (16 probes without the proof) mean the queue does not hang connects
// here, which on Linux shows a broken helper.
const (
	blackholeNoneConnected = "timed out with none connected"
	blackholeDialFailed    = "failed in another way"
	blackholeNotHanging    = "was refused or reset instead of hanging"
	blackholeNoProof       = "gave no proof of a full queue"
)

// DeadAddr returns "host:port" where a connect is refused at once, for the error path of a client:
// the port is bound to a socket that never listens, so the kernel answers each connect with a
// reset, until tb's cleanup closes it. While it is held no other socket binds the same address and
// port, so the test's own servers cannot get it (a FreePort port, by contrast, is free again at
// once). Some systems still let a wildcard listener with SO_REUSEADDR (Go sets it) bind 0.0.0.0 on
// that port: Linux does not, FreeBSD does, and there a connect to host:port still goes to the held
// socket and is refused (TestDeadAddrWildcardListener checks this on the systems it runs on).
// DeadAddr dials the address once (within 2 s, not bounded by NNTP_TEST_DEADLINE) and skips the
// test where that connect is not refused (a system that binds foreign addresses, a firewall that
// drops resets on loopback). host is an IP address ("" is 127.0.0.1), and the returned address
// names it in its plain form (::ffff:127.0.0.1 gives "127.0.0.1:port"); a name, an address with a
// zone and the unspecified addresses (0.0.0.0, ::) fail tb, and where host cannot be bound here
// the test is skipped. Unix only: elsewhere the test is skipped.
func DeadAddr(tb testing.TB, host string) string {
	tb.Helper()
	fd, ip := boundSocket(tb, "dead address", host)
	addr := hostPort(ip, socketPort(tb, "dead address", fd))
	c, err := net.DialTimeout("tcp", addr, deadProbe)
	var ne net.Error
	switch {
	case err == nil:
		_ = c.Close()
		tb.Skipf("dead address: a connect to %s %s", addr, deadAnswered)
	case errors.Is(err, syscall.ECONNREFUSED):
		return addr
	case errors.As(err, &ne) && ne.Timeout():
		tb.Skipf("dead address: a connect to %s %s within %v: %v", addr, deadNoAnswer, deadProbe, err)
	default:
		tb.Skipf("dead address: a connect to %s %s: %v", addr, deadFailed, err)
	}
	return ""
}

// BlackholeAddr returns "host:port" where a connect hangs: nothing answers it, as with a host that
// is down or a firewall that drops packets, so only the client's own connect timeout ends it. The
// socket listens with a backlog of 0, never accepts, and BlackholeAddr fills its accept queue with
// probe connects (held until tb's cleanup): once at least one has connected and the next two in a
// row time out (500 ms each), the queue is full and further connects hang. A probe that connects
// after a timeout shows the queue was not full yet and the count starts again. The probes do not
// follow NNTP_TEST_DEADLINE: a call takes about a second, at most 16 probes (8 s). The test is
// skipped where this cannot be shown: a connect to the full queue is refused or reset (FreeBSD
// resets it), the first probe times out with none connected, a probe fails in another way (no free
// descriptor or port), or 16 probes pass without the proof; and where host cannot be bound here.
// host is taken as by DeadAddr: an IP address ("" is 127.0.0.1) in its plain form; a name, a zone
// and 0.0.0.0 or :: fail tb. Unix only: elsewhere the test is skipped.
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
				tb.Skipf("blackhole address: the first connect to %s %s, so the queue cannot be "+
					"shown full", addr, blackholeNoneConnected)
			}
			timeouts++
			if timeouts == blackholeTimeouts {
				return addr
			}
			continue
		}
		if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) {
			tb.Skipf("blackhole address: a connect to %s %s (%d connected before): %v",
				addr, blackholeNotHanging, connected, err)
		}
		if err != nil {
			tb.Skipf("blackhole address: a probe connect to %s %s: %v", addr, blackholeDialFailed, err)
		}
		tb.Cleanup(func() { _ = c.Close() })
		connected++
		timeouts = 0
	}
	tb.Skipf("blackhole address: %d connects to %s %s (%d connected)",
		blackholeProbes, addr, blackholeNoProof, connected)
	return ""
}

// hostPort joins ip and port for a dial.
func hostPort(ip net.IP, port int) string {
	return net.JoinHostPort(ip.String(), strconv.Itoa(port))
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
