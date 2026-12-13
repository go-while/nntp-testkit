package fakeserver

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func filed(st *Store, id string) bool {
	_, _, ok := st.ByMessageID(id)
	return ok
}

// StoreOptions.BeforeReply sees every reply's first line, may hold one until released, and
// for POST runs before the 340 and, after the filing, before the final 240.
func TestStoreBeforeReply(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	calls := make(chan string, 16) // "CMD code"
	st := testStore()
	s := New(t, Options{Store: st, StoreOpts: StoreOptions{
		BeforeReply: func(c *Conn, cmd, line, status string) {
			calls <- cmd + " " + status[:3]
			if line == "ARTICLE <a1@x>" {
				entered <- struct{}{}
				c.Wait(release)
			}
			if cmd == "POST" && strings.HasPrefix(status, "240") && !filed(st, "<p@x>") {
				t.Error("the posted article is not filed when the hook of the 240 runs")
			}
		},
	}})
	c := dialRaw(t, s.Addr(), 150*time.Millisecond)
	if _, err := c.ReadGreeting(); err != nil {
		t.Fatal(err)
	}
	if err := c.Send("ARTICLE <a1@x>\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("BeforeReply did not run for ARTICLE")
	}
	if _, _, err := c.ReadStatus(); err == nil || !isTimeout(err) {
		t.Fatalf("reply while held: %v", err)
	}
	close(release)
	c.Deadline = 2 * time.Second
	wantStatus(t, c, 220)
	c.ReadDotLines()
	wantCode(t, c, "POST", 340)
	sendArticle(t, c, []string{"Newsgroups: alt.test", "From: p@x", "Subject: p", "Message-ID: <p@x>", "", "body"})
	wantStatus(t, c, 240)
	wantCode(t, c, "QUIT", 205)
	var got []string
	for len(calls) > 0 {
		got = append(got, <-calls)
	}
	want := []string{"ARTICLE 220", "POST 340", "POST 240", "QUIT 205"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("hook calls %q, want %q", got, want)
	}
}
