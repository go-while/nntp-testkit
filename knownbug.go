package testkit

import (
	"os"
	"testing"
)

// EnvKnownBugs is the environment variable that makes KnownBug run its tests: the value "fail"
// (exactly that) runs them; any other value, or none, skips them.
const EnvKnownBugs = "NNTP_TEST_KNOWN_BUGS"

// KnownBug marks a test that shows a known, still open bug of the code under test. By default
// it skips the test, naming the bug ("known bug <id>: <what>"), so a suite stays green while the
// bug is open. With NNTP_TEST_KNOWN_BUGS=fail it only logs that line and returns: the test runs
// and fails while the bug is there, which is the mode for working on the fix. Call it at the
// start of the test, on the test's own goroutine (a skip ends the goroutine it runs on), before
// anything is started. When the bug is fixed, remove the call.
func KnownBug(tb testing.TB, id, what string) {
	tb.Helper()
	if os.Getenv(EnvKnownBugs) == "fail" {
		tb.Logf("known bug %s: %s", id, what)
		return
	}
	tb.Skipf("known bug %s: %s (%s=fail runs it)", id, what, EnvKnownBugs)
}
