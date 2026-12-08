package testkit

import (
	"testing"
)

// TestKnownBug: KnownBug skips, naming the bug and the way to run it, unless
// NNTP_TEST_KNOWN_BUGS is exactly "fail"; then it returns and the test goes on.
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
			switch {
			case tc.skip && msg != want:
				t.Errorf("KnownBug ended with %q, want %q", msg, want)
			case !tc.skip && msg != "":
				t.Errorf("KnownBug ended with %q, want it to return", msg)
			}
		})
	}
}
