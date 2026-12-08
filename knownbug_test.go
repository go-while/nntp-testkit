package testkit

import (
	"slices"
	"testing"
)

// TestKnownBug: KnownBug skips, naming the bug and the way to run it, unless
// NNTP_TEST_KNOWN_BUGS is exactly "fail"; then it logs the bug and returns, and the test goes
// on. Either way it calls Helper, so its line points at the caller.
func TestKnownBug(t *testing.T) {
	for _, tc := range []struct {
		env  string
		skip bool
	}{
		{"", true},
		{"1", true},
		{"FAIL", true},
		{"fail ", true},
		{"fail", false},
	} {
		t.Run("env="+tc.env, func(t *testing.T) {
			t.Setenv(EnvKnownBugs, tc.env)
			s := &skipTB{TB: t}
			msg := s.run(func(tb testing.TB) { KnownBug(tb, "NC-12", "GROUP after a cache miss") })
			want := "skip: known bug NC-12: GROUP after a cache miss (NNTP_TEST_KNOWN_BUGS=fail runs it)"
			var wantLogs []string
			if !tc.skip {
				want = ""
				wantLogs = []string{"known bug NC-12: GROUP after a cache miss"}
			}
			if msg != want {
				t.Errorf("KnownBug ended with %q, want %q", msg, want)
			}
			if !slices.Equal(s.logs, wantLogs) {
				t.Errorf("KnownBug logged %q, want %q", s.logs, wantLogs)
			}
			if s.helpers == 0 {
				t.Error("KnownBug did not call tb.Helper, so its skip or log line points into the kit")
			}
		})
	}
}
