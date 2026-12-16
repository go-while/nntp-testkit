package fakeserver

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"

	testkit "github.com/go-while/nntp-testkit"
	"github.com/go-while/nntp-testkit/client"
	"github.com/go-while/nntp-testkit/tlscert"
)

// TestTLSDribble: with Options.TLSDribble the handshake of implicit TLS and of STARTTLS is a
// record header and then one byte per gap; it counts as failed and in TLSDribbles.
func TestTLSDribble(t *testing.T) {
	const gap = 50 * time.Millisecond
	cfg := tlscert.NewCA(t).Issue(t, tlscert.Options{}).ServerConfig()
	read := func(t *testing.T, r io.Reader) {
		t.Helper()
		head := make([]byte, 5)
		if _, err := io.ReadFull(r, head); err != nil || !bytes.Equal(head, []byte{0x16, 3, 3, 0x3f, 0xff}) {
			t.Fatalf("record header %x, %v", head, err)
		}
		start := time.Now()
		one := make([]byte, 1)
		for i := 0; i < 3; i++ {
			if _, err := io.ReadFull(r, one); err != nil {
				t.Fatalf("byte %d: %v", i+1, err)
			}
		}
		if took := time.Since(start); took < 2*gap {
			t.Errorf("3 bytes in %v, want one per %v", took, gap)
		}
	}
	check := func(t *testing.T, s *Server) {
		t.Helper()
		testkit.WaitFor(t, 5*time.Second, "the dribble to end", func() bool { return s.TLSFailed() == 1 })
		d := s.TLSDribbles()
		if len(d) != 1 || d[0].Bytes < 3 || d[0].Start.IsZero() || s.TLSHandshakes() != 0 {
			t.Errorf("TLSDribbles %+v, TLSHandshakes %d", d, s.TLSHandshakes())
		}
	}
	t.Run("implicit", func(t *testing.T) {
		s := New(t, Options{TLS: cfg, TLSDribble: gap})
		conn, err := net.Dial("tcp", s.Addr())
		if err != nil {
			t.Fatal(err)
		}
		read(t, conn)
		conn.Close()
		check(t, s)
	})
	t.Run("starttls", func(t *testing.T) {
		s := New(t, Options{TLSDribble: gap, Store: testStore(), StoreOpts: StoreOptions{StartTLS: &StartTLSOptions{Config: cfg}}})
		c := client.Dial(t, s.Addr())
		wantCode(t, c, "STARTTLS", 382)
		read(t, c.R)
		c.Close()
		check(t, s)
	})
}
