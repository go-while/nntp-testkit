//go:build unix

package testkit

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestDeadAddr: a connect to the address is refused at once, nobody can listen on it while
// the test holds it, and after the test's cleanup the port is free again.
func TestDeadAddr(t *testing.T) {
	for _, host := range []string{"", "::1"} {
		t.Run("host="+host, func(t *testing.T) {
			var addr string
			t.Run("held", func(t *testing.T) {
				addr = DeadAddr(t, host)
				start := time.Now()
				c, err := net.DialTimeout("tcp", addr, 5*time.Second)
				if err == nil {
					_ = c.Close()
					t.Fatalf("a dial to %s connected", addr)
				}
				if !errors.Is(err, syscall.ECONNREFUSED) {
					t.Fatalf("dial %s: %v, want connection refused", addr, err)
				}
				if d := time.Since(start); d > 2*time.Second {
					t.Errorf("the refusal took %v", d)
				}
				if l, err := net.Listen("tcp", addr); err == nil {
					_ = l.Close()
					t.Errorf("a listener took %s while DeadAddr held it", addr)
				}
			})
			if addr == "" {
				return // skipped: no such address here
			}
			l, err := net.Listen("tcp", addr)
			if err != nil {
				t.Errorf("listen on %s after the cleanup: %v", addr, err)
				return
			}
			_ = l.Close()
		})
	}
}

// TestBlackholeAddr: a connect to the address neither connects nor is refused; only the
// caller's timeout ends it.
func TestBlackholeAddr(t *testing.T) {
	for _, host := range []string{"", "::1"} {
		t.Run("host="+host, func(t *testing.T) {
			addr := BlackholeAddr(t, host)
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
		})
	}
}

// TestAddrNotIP: DeadAddr and BlackholeAddr fail on a host that is no IP address.
func TestAddrNotIP(t *testing.T) {
	for name, fn := range map[string]func(testing.TB, string) string{"DeadAddr": DeadAddr, "BlackholeAddr": BlackholeAddr} {
		f := &fatalTB{TB: t}
		msg := f.run(func(tb testing.TB) { fn(tb, "localhost") })
		if want := strconv.Quote("localhost") + " is not an IP address"; !strings.Contains(msg, want) {
			t.Errorf("%s(localhost) failed with %q, want it to say %q", name, msg, want)
		}
	}
}
