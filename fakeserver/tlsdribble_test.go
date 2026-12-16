package fakeserver

import (
	"bytes"
	"crypto/tls"
	"errors"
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
		got := make([]byte, 5)
		for i := range got {
			if _, err := io.ReadFull(r, got[i:i+1]); err != nil {
				t.Fatalf("byte %d: %v", i+1, err)
			}
		}
		if took := time.Since(start); took < 4*gap {
			t.Errorf("5 bytes in %v, want one per %v", took, gap)
		}
		if !bytes.Equal(got, []byte{0x02, 0x00, 0x3f, 0xfb, 0}) {
			t.Errorf("record starts %x, want a ServerHello header announcing 16379 bytes", got)
		}
	}
	check := func(t *testing.T, s *Server) {
		t.Helper()
		testkit.WaitFor(t, 5*time.Second, "the dribble to end", func() bool { return s.TLSFailed() == 1 })
		d := s.TLSDribbles()
		if len(d) != 1 || d[0].Bytes < 5 || d[0].Start.IsZero() || s.TLSHandshakes() != 0 {
			t.Errorf("TLSDribbles %+v, TLSHandshakes %d", d, s.TLSHandshakes())
		}
	}
	t.Run("implicit", func(t *testing.T) {
		s := New(t, Options{TLS: cfg, TLSDribble: gap})
		conn, err := net.Dial("tcp", s.Addr())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		read(t, conn)
		conn.Close()
		check(t, s)
	})
	// a real TLS client waits for the rest of the ServerHello until its own deadline
	t.Run("tls-client", func(t *testing.T) {
		s := New(t, Options{TLS: cfg, TLSDribble: gap})
		conn, err := net.Dial("tcp", s.Addr())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		start := time.Now()
		_ = conn.SetDeadline(start.Add(8 * gap))
		err = tls.Client(conn, &tls.Config{InsecureSkipVerify: true}).Handshake()
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() || time.Since(start) < 8*gap {
			t.Errorf("handshake ended after %v with %v, want the client's timeout after %v", time.Since(start), err, 8*gap)
		}
	})
	t.Run("starttls", func(t *testing.T) {
		s := New(t, Options{TLSDribble: gap, Store: testStore(), StoreOpts: StoreOptions{StartTLS: &StartTLSOptions{Config: cfg}}})
		c := client.Dial(t, s.Addr())
		wantCode(t, c, "STARTTLS", 382)
		_ = c.Conn.SetDeadline(time.Now().Add(5 * time.Second))
		read(t, c.R)
		c.Close()
		check(t, s)
	})
}
