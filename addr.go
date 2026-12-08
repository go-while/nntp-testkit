package testkit

import (
	"errors"
	"net"
	"strconv"
	"syscall"
	"testing"
)

// FreePortOn is FreePort for another local address: a TCP port of host (an IP address such as
// "127.0.0.2" or "::1"; "" is 127.0.0.1) that was free a moment ago and is not in use on 0.0.0.0
// or [::] either. Where host cannot be bound here (no IPv6, macOS without an alias for
// 127.0.0.2, an address of another machine) the test is skipped with the reason. A host that is
// no IP address (a name, an address with a zone), an unspecified address (0.0.0.0, ::), and any
// other listen error fail tb.
func FreePortOn(tb testing.TB, host string) int {
	tb.Helper()
	ip := parseHost(tb, "free port", host)
	return freePort(tb, ip.String(), true)
}

// freePort is FreePort on host: it listens on port 0 and closes the listener, and tries again
// while the port is in use on a wildcard address. With skip set an address this system cannot
// bind skips the test instead of failing it.
func freePort(tb testing.TB, host string, skip bool) int {
	tb.Helper()
	for range freePortTries {
		l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			if skip && unavailable(err) {
				tb.Skipf("free port: %s cannot be bound here: %v", host, err)
			}
			tb.Fatalf("free port: %v", err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		if wildcardFree(port) {
			return port
		}
	}
	tb.Fatalf("free port: %d ports of %s were all in use on 0.0.0.0 or [::]", freePortTries, host)
	return 0
}

// parseHost returns host as an IP address ("" is 127.0.0.1) and fails tb, naming what, when it
// is none or the unspecified address: a socket on 0.0.0.0 or :: holds the port on every local
// address of its family (on Linux with bindv6only=1 not on IPv4), while a dial to it reaches
// whatever the system maps it to, so the address could not say what was held.
func parseHost(tb testing.TB, what, host string) net.IP {
	tb.Helper()
	if host == "" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if ip == nil {
		tb.Fatalf("%s: %q is not an IP address", what, host)
	}
	if ip.IsUnspecified() {
		tb.Fatalf("%s: %q is the unspecified address; name a local one such as 127.0.0.1 or ::1",
			what, host)
	}
	return ip
}

// unavailable reports whether err says this system has no such local address or no such
// address family (an IPv6 address on a host without IPv6).
func unavailable(err error) bool {
	return errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT) ||
		errors.Is(err, syscall.EPROTONOSUPPORT)
}

// hostPort joins ip and port for a dial.
func hostPort(ip net.IP, port int) string {
	return net.JoinHostPort(ip.String(), strconv.Itoa(port))
}
