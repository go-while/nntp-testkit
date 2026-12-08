package testkit

import (
	"net"
	"strconv"
	"strings"
	"testing"
)

// TestFreePortOn takes a port on each loopback form and listens on it. 127.0.0.2 needs an alias
// on macOS and ::1 needs IPv6: where the system lacks them FreePortOn skips that case.
func TestFreePortOn(t *testing.T) {
	for _, host := range []string{"", "127.0.0.1", "127.0.0.2", "::1"} {
		t.Run("host="+host, func(t *testing.T) {
			port := FreePortOn(t, host)
			if port <= 0 {
				t.Fatalf("FreePortOn(%q) = %d", host, port)
			}
			h := host
			if h == "" {
				h = "127.0.0.1"
			}
			if !wildcardFree(port) {
				t.Errorf("FreePortOn(%q) returned %d, which is in use on a wildcard address", host, port)
			}
			l, err := net.Listen("tcp", net.JoinHostPort(h, strconv.Itoa(port)))
			if err != nil {
				t.Fatalf("listen on the free port %s: %v", net.JoinHostPort(h, strconv.Itoa(port)), err)
			}
			_ = l.Close()
		})
	}
}

// TestFreePortOnNotIP: a name or an address with a zone is no host for FreePortOn.
func TestFreePortOnNotIP(t *testing.T) {
	for _, host := range []string{"localhost", "fe80::1%lo0", "127.0.0.1:119"} {
		f := &fatalTB{TB: t}
		msg := f.run(func(tb testing.TB) { FreePortOn(tb, host) })
		if want := strconv.Quote(host) + " is not an IP address"; !strings.Contains(msg, want) {
			t.Errorf("FreePortOn(%q) failed with %q, want it to say %q", host, msg, want)
		}
	}
}
