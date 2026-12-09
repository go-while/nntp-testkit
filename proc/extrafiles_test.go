package proc

import (
	"bufio"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	testkit "github.com/go-while/nntp-testkit"
)

// TestStartTCPExtraFiles hands echo-server a listening socket from testkit.ListenFree as fd 3:
// it greets on that address, also when Ulimit puts /bin/sh in between, and once it is stopped
// nothing accepts there any more, since proc closed the test's copy after the start.
func TestStartTCPExtraFiles(t *testing.T) {
	bin := buildEcho(t)
	for _, tc := range []struct {
		name   string
		ulimit []string
	}{{"plain", nil}, {"ulimit", []string{"-n 256"}}} {
		t.Run(tc.name, func(t *testing.T) {
			l, addr := testkit.ListenFree(t)
			f, err := l.File()
			if err != nil {
				t.Fatal(err)
			}
			_ = l.Close()
			p := StartTCP(t, Options{
				Path:       bin,
				Args:       []string{"-fd", "3"},
				ExtraFiles: []*os.File{f},
				Ulimit:     tc.ulimit,
			}, addr)
			c, err := net.DialTimeout("tcp", addr, 5*time.Second)
			if err != nil {
				t.Fatalf("dial %s: %v", addr, err)
			}
			_ = c.SetDeadline(time.Now().Add(5 * time.Second))
			line, err := bufio.NewReader(c).ReadString('\n')
			_ = c.Close()
			if err != nil || !strings.HasPrefix(line, "200 proc-echo ready") {
				t.Fatalf("greeting on %s = %q, %v", addr, line, err)
			}
			p.Stop()
			if testkit.Listening(addr) {
				t.Errorf("%s still accepts after Stop: the test kept a copy of the socket", addr)
			}
		})
	}
}
