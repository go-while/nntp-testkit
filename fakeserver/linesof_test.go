package fakeserver

import (
	"net"
	"reflect"
	"testing"
	"time"

	testkit "github.com/go-while/nntp-testkit"
)

// TestLinesOfRanges: LinesOf splits Lines() by connection, the line a Handler closes on
// included; Ranges parses the range commands from an index on.
func TestLinesOfRanges(t *testing.T) {
	s := New(t, Options{NoGreeting: true, Handler: func(c *Conn) {
		for {
			line, err := c.ReadLine()
			if err != nil || line == "CLOSE" {
				return // closes right after reading the line
			}
		}
	}})
	wait := func(n int) {
		testkit.WaitFor(t, 5*time.Second, "client lines", func() bool { return len(s.Lines()) >= n })
	}
	send := func(lines string) {
		conn, err := net.Dial("tcp", s.Addr())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.Write([]byte(lines)); err != nil {
			t.Fatal(err)
		}
	}
	send("GROUP a\r\nCLOSE\r\n")
	wait(2)
	send("xover 5-9\r\nOVER 7-\r\nLISTGROUP g.x 3\r\nHDR Subject <a@b>\r\nXHDR Lines 2-x\r\nLISTGROUP\r\nDATE\r\nCLOSE\r\n")
	wait(10)
	if got := s.LinesOf(1); !reflect.DeepEqual(got, []string{"GROUP a", "CLOSE"}) {
		t.Errorf("LinesOf(1) = %q", got)
	}
	if got := s.LinesOf(2); len(got) != 8 || got[0] != "xover 5-9" || got[7] != "CLOSE" {
		t.Errorf("LinesOf(2) = %q", got)
	}
	if got := s.LinesOf(3); got != nil {
		t.Errorf("LinesOf(3) = %q, want nil", got)
	}
	want := []RangeCmd{
		{Index: 2, Conn: 2, Cmd: "XOVER", Range: "5-9", Low: 5, High: 9},
		{Index: 3, Conn: 2, Cmd: "OVER", Range: "7-", Low: 7, Open: true},
		{Index: 4, Conn: 2, Cmd: "LISTGROUP", Group: "g.x", Range: "3", Low: 3, High: 3},
		{Index: 5, Conn: 2, Cmd: "HDR", Field: "Subject", Range: "<a@b>"},
		{Index: 6, Conn: 2, Cmd: "XHDR", Field: "Lines", Range: "2-x"},
		{Index: 7, Conn: 2, Cmd: "LISTGROUP"},
	}
	if got := s.Ranges(0); !reflect.DeepEqual(got, want) {
		t.Errorf("Ranges(0):\n got %+v\nwant %+v", got, want)
	}
	if got := s.Ranges(4); !reflect.DeepEqual(got, want[2:]) {
		t.Errorf("Ranges(4) = %+v", got)
	}
	if got := s.Ranges(100); got != nil {
		t.Errorf("Ranges(100) = %+v, want nil", got)
	}
}
