// Package testkit is the root of nntp-testkit: shared NNTP test tools (a scripted or stateful fake
// server, a strict test client, an external-process runner) for projects that implement or consume
// NNTP. Only the standard library is used.
//
// The sub-packages are client, fakeserver, proc, conformance, yenc, canlock and mailrec. This
// package holds what they share, the hang guard (Deadline), and small helpers for any test:
// WaitFor polls a condition within a deadline (WaitForErr one that gives a reason, Poll and
// PollErr without failing a tb, for t.Cleanup), FreePort picks a TCP port for a server that must
// be told one (FreePortOn on another local address; ListenFree a listener whose port stays bound),
// DeadAddr and BlackholeAddr give addresses where a connect is refused or hangs, Listening probes
// whether something accepts connections on an address, and ShortTempDir makes a temporary
// directory whose path is short enough for a unix-domain socket (MaxSocketPath, SocketPathFits;
// t.TempDir() often is not). KnownBug marks a test that shows a known open bug: skipped unless
// NNTP_TEST_KNOWN_BUGS=fail.
package testkit

import (
	"os"
	"time"
)

// DefaultDeadline is the hang guard when NNTP_TEST_DEADLINE is not set.
const DefaultDeadline = 60 * time.Second

// EnvDeadline is the environment variable that overrides the hang guard: a Go duration such as
// "120s".
const EnvDeadline = "NNTP_TEST_DEADLINE"

// Deadline returns the hang guard of the kit: the outer bound of every blocking step (dial,
// read, write, waits; the exceptions are BlackholeAddr's probes and DeadAddr's check dial, which
// use fixed times, see there). It only stops a hung test; a passing test never waits on it. It
// is NNTP_TEST_DEADLINE when that is a positive duration, else DefaultDeadline. Each package
// also accepts an explicit deadline per server or connection, which wins over this default.
func Deadline() time.Duration {
	return deadlineFromEnv(os.Getenv(EnvDeadline), DefaultDeadline)
}

// deadlineFromEnv parses v; an empty, invalid or non-positive value gives def.
func deadlineFromEnv(v string, def time.Duration) time.Duration {
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return def
	}
	return d
}
