//go:build !unix

package testkit

import "testing"

// DeadAddr returns "host:port" where a connect is refused at once. It needs a socket that is
// bound and never listens, which this package makes on Unix only: here it skips the test.
func DeadAddr(tb testing.TB, host string) string {
	tb.Helper()
	tb.Skip("dead address: Unix only")
	return ""
}

// BlackholeAddr returns "host:port" where a connect hangs. It needs a listen backlog of 0 set
// on a raw socket, which this package does on Unix only: here it skips the test.
func BlackholeAddr(tb testing.TB, host string) string {
	tb.Helper()
	tb.Skip("blackhole address: Unix only")
	return ""
}
