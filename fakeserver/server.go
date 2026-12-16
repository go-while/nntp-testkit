package fakeserver

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	testkit "github.com/go-while/nntp-testkit"
)

// DefaultGreeting is the greeting written when Options.Greeting is empty; a Store server with
// StoreOpts.ReaderOnly greets with DefaultGreetingNoPost instead (RFC 3977 5.1.1: 201 when
// posting is prohibited).
const DefaultGreeting = "200 fakeserver ready"

// DefaultGreetingNoPost is the greeting of a read-only Store server.
const DefaultGreetingNoPost = "201 fakeserver ready (no posting)"

// Options configures a Server.
//
// Precedence: RawStall wins over everything (no TLS, no greeting, no Handler/Store/Script).
// Otherwise the greeting is written unless NoGreeting; then Handler runs when set (with
// NoGreeting it may write its own, possibly delayed, greeting), else Store when set, else Script.
// With NoGreeting and no Handler neither Store nor Script runs: lines are only recorded.
type Options struct {
	Addr       string        // listen address, default "127.0.0.1:0"
	Greeting   string        // default DefaultGreeting (DefaultGreetingNoPost for a read-only Store)
	NoGreeting bool          // no greeting; without Handler: never write (greeting stall), reads are still recorded
	RawStall   bool          // accept TCP, never write (TLS-handshake / SOCKS stall); bytes read are discarded
	TLS        *tls.Config   // non-nil: TLS server on every accepted conn from the first byte (cert from TLSConfig); STARTTLS is StoreOpts.StartTLS / PeerOptions.StartTLS
	TLSDribble time.Duration // >0: every TLS handshake (Options.TLS, STARTTLS) is a stall: a record header announcing a 16383-byte handshake record, then that record one byte every TLSDribble (a ServerHello header announcing 16379 bytes, then zeros), until a write fails (the client closed; after the whole record nothing is written, so then only Close or Deadline end it), Close or Deadline; it counts as failed (TLSFailed, TLSDribbles)
	Script     []Step        // run sequentially on every connection after the greeting
	Handler    func(*Conn)   // replaces Script and Store when set; the conn is closed when it returns
	Store      *Store        // stateful mode: the store handler when Handler is nil (see storeHandler)
	StoreOpts  StoreOptions  // options of the store handler
	Faults     Faults        // fault hooks of Store and Script mode and LineHandler; copied by New/Start
	Deadline   time.Duration // hang guard; 0 = testkit.Deadline(); also bounds every TLS handshake

	// MaxLine caps one client line, the line end included (so a line of 65534 characters and
	// CRLF is the longest that DefaultMaxLine lets through): 0 = DefaultMaxLine (64 KiB),
	// negative = no cap. A client that sends more (an endless line) gets its connection closed
	// and Notes() a note; the line is never held whole, and ReadLine returns ErrLineTooLong.
	// It is no RFC limit (RFC 3977 3.1: 512 bytes for commands; RFC 5322 2.1.1: 998 characters
	// per article line); it only stops runaway memory. It applies to every mode (Script,
	// Store, Peer, LineHandler) and to the lines of a dot block.
	MaxLine int

	// MaxBlock caps one dot block a handler reads with ReadDotBlock (POST, IHAVE and TAKETHIS
	// payloads, Step.ReadDot): the bytes before the "." terminator, line ends included. 0 =
	// DefaultMaxBlock (64 MiB), negative = no cap. Over it: ErrBlockTooLong, a note, the
	// connection is closed. (The raw mode of cmd/nntp-fakeserver reads its own blocks and uses a
	// default of 16 MiB for 0.)
	MaxBlock int

	// MaxConns > 0 limits the simultaneous connections: one more gets MaxConnsGreeting and is
	// closed, like a provider's per-account limit. It counts in Accepted but never in Open.
	MaxConns         int
	MaxConnsGreeting string // default "502 Too many connections"
}

// Options.Deadline bounds exactly: the polls of WaitOpen (d is raised to it) and WaitLines, the
// wait of Close for the connection goroutines, and every server-side sleep (Step.Delay,
// Faults.Delay, PeerOptions.StallModeStream are capped at it). Server-side reads have no
// deadline: a connection is held until the client closes it or Close.

// Step is one scripted exchange.
//
// A client line that does not match the current step's Expect gets
// "500 fakeserver: unexpected <line>", is recorded in Mismatches() and the same step waits for
// the next line. After the last step the connection keeps reading and recording lines (no
// replies) until EOF/error, so Open() drops only when the client closes. Hang steps also keep
// reading (after their Delay and Reply, when set).
type Step struct {
	Expect     string        // regexp, anchored ^…$, matched against the client line; "" matches any line
	ReadDot    bool          // after the match, read a dot-terminated block (POST/TAKETHIS payload)
	Delay      time.Duration // before replying; capped at Options.Deadline
	Reply      []string      // lines written with CRLF; multi-line replies include their "." line
	Hang       bool          // after the match (and ReadDot, Delay, Reply), never reply again; held until Close
	CloseAfter bool          // close the connection after the reply
	Compress   bool          // after the reply (e.g. "206 Compression active"), compress both directions (Conn.StartCompress)
	// CompressShape shapes the compressed output stream of a Compress step (see CompressShape);
	// EmptyFlushWith206 and With206 go with the step's reply when that is a 206.
	CompressShape CompressShape
}

// StoreOptions configures the store handler (Options.StoreOpts, StoreHandler).
type StoreOptions struct {
	User, Pass  string   // non-empty: AUTHINFO USER/PASS required (POST before auth → 480)
	ReaderOnly  bool     // no posting
	OverviewFmt []string // LIST OVERVIEW.FMT lines; empty = the handler's default

	// GroupNumbers changes the numbers that GROUP, LISTGROUP and LIST ACTIVE report for a group,
	// per connection (conn is Conn.ID): e.g. a lagging frontend of a server farm (a lower High on
	// some connections), "211 0 0 0" for an empty group, or Store.HighestExisting. It only
	// changes what is reported; the articles served stay the stored ones.
	GroupNumbers func(conn int, g Group) Group

	// ListgroupRange is how LISTGROUP treats its range argument: "" as RFC 3977 does; "reject"
	// answers 501 to the range form (RFC 977/2980 servers); "ignore" lists the whole group.
	ListgroupRange string

	// NoOver and NoXover make OVER or XOVER an unknown command (500), like servers that have
	// only one of them; NoOver also drops "OVER MSGID" from CAPABILITIES.
	NoOver, NoXover bool

	// NoHdr and NoXhdr make HDR or XHDR an unknown command (500); NoHdr also drops "HDR" from
	// CAPABILITIES and makes LIST HEADERS a 501.
	NoHdr, NoXhdr bool

	// NoNewnews makes NEWNEWS an unknown command (500) and drops it from CAPABILITIES and
	// HELP, as on the many servers that do not offer it. INN with NEWNEWS disabled answers
	// "502 NEWNEWS command disabled by administrator" instead: Faults.Override "NEWNEWS".
	NoNewnews bool

	// EmptyOverReply replaces the 423 that OVER/XOVER answer for a range without articles,
	// e.g. {"420 No article(s) selected"} (older servers) or {"224 Overview follows", "."}.
	EmptyOverReply []string

	// MaxOverRange > 0 caps the size of one OVER/XOVER range (an open range ends at High):
	// a larger range gets OverRangeTooLarge when set (e.g. {"501 Range too large"}), else the
	// records of its first MaxOverRange numbers only, as providers that truncate do.
	MaxOverRange      int64
	OverRangeTooLarge []string

	// OverviewFields changes the fields of every OVER/XOVER line before they are joined:
	// fields[0] is the article number, then Subject, From, Date, Message-ID, References,
	// :bytes, :lines and "Xref: ..."; conn is Conn.ID and group the group the line is for. It
	// returns the fields to send (it may change, drop or add fields). Use it for overview data
	// that differs from the articles, e.g. a Message-ID that is not the one in the article's
	// header (an overview database out of step with the spool).
	OverviewFields func(conn int, group string, fields []string) []string

	// HdrLines changes the lines of a HDR/XHDR reply ("number value", without the status line
	// and the terminator) before they are sent; conn is Conn.ID, group the group the lines are
	// for and field the requested header. It returns the lines to send (change, drop, add):
	// header data out of step with the articles, as OverviewFields for OVER.
	HdrLines func(conn int, group, field string, lines []string) []string

	// BeforeReply runs on the connection's goroutine before every reply is written, as
	// PeerOptions.BeforeReply does (POST: the 340 and the final 240/441 are two replies, and the
	// article is filed before the hook of the final one runs): cmd is the upper-cased command,
	// line the client line, status the first line of the reply about to be written (before
	// Faults). It may block, e.g. on Conn.Wait(ch); a reply held when the server closes is not
	// sent.
	BeforeReply func(c *Conn, cmd, line, status string)

	// Compress offers COMPRESS DEFLATE (RFC 8054): CAPABILITIES lists "COMPRESS DEFLATE"
	// while compression is off (after authentication when it is required), and COMPRESS
	// answers 206 and compresses both directions from the CRLF of the 206 on (Conn.StartCompress);
	// 501 for a missing or syntactically invalid algorithm (names are case-sensitive:
	// "deflate" is invalid), 502 once compression is active, 503 for another algorithm, 480
	// before required authentication. AUTHINFO after it gets 502 (it is only taken before
	// authentication, and COMPRESS needs that first). Off: COMPRESS is an unknown command (500).
	Compress bool

	// CompressOutputOnly offers COMPRESS like Compress (which need not be set too), but after
	// the 206 only the server's output is deflated and the client's input is read without
	// inflating it (Conn.StartCompressOutputOnly): a broken server, for client tests.
	CompressOutputOnly bool

	// CompressShape shapes the compressed output stream after the 206: the flush (sync, zlib's
	// partial flush like INN's nnrpd, or a final block with trailing bytes), the compressed
	// bytes cut into several socket writes, an empty flush in the packet of the 206 line. The
	// zero value is the default: every write sync-flushed and sent in one socket write. It
	// applies to Compress and CompressOutputOnly (see CompressShape).
	CompressShape CompressShape

	// CompressBeforeAuth makes a server with User or Pass set list "COMPRESS DEFLATE" before
	// authentication and take COMPRESS then, as INN's nnrpd does (COMPRESS is not a reading
	// command): the other commands but CAPABILITIES, MODE, HELP, AUTHINFO, DATE and QUIT still
	// answer 480 until AUTHINFO succeeds, and a client that compressed before logging in cannot
	// log in afterwards (AUTHINFO is 502 once compression is active, RFC 8054 2.2.2), so
	// CAPABILITIES then lists AUTHINFO without arguments. Needs Compress or CompressOutputOnly;
	// without User and Pass it changes nothing.
	CompressBeforeAuth bool

	// StartTLS offers STARTTLS (RFC 4642): "STARTTLS" in CAPABILITIES while the connection is
	// plain, 382 and the upgrade, then 502 (see StartTLSOptions for the rules and test knobs).
	// nil: STARTTLS is an unknown command (500).
	StartTLS *StartTLSOptions
}

// Faults are fault hooks keyed by upper-cased command name ("ARTICLE"). They apply in Store
// mode, in Script mode and to a LineHandler only: another Handler cannot apply them. New and
// Start copy the maps, so changing Options.Faults afterwards has no effect (and does not race);
// do not mutate the maps while New or Start runs.
//
// In Script mode: Delay and Override apply to the Reply of a matched step (not to the
// "500 fakeserver: unexpected" answer of a mismatch); Delay runs after the step's own Delay;
// CloseAfter counts every client line read with ReadLine on the connection (mismatches and the
// lines after the last step included) and closes after the reply to the N-th; DropInMultiline
// counts every reply line, the status line included, and closes after N of them when the reply
// is longer (0 = close before writing anything). A Hang step holds its connection: the faults
// no longer apply after its reply.
//
// The faults apply in this order: Delay; OverrideLine, else Override; LongLine;
// DropInMultiline; then the reply is written, through Drip when set (else Split; DropAfterBytes
// cuts the bytes at any rate), and Endless goes on from there; Trailing follows a reply that
// was written whole. OverrideLine is keyed by the whole client line, normalised as the command upper-cased,
// a keyword first argument upper-cased too (LIST, MODE, AUTHINFO, COMPRESS, CAPABILITIES and the
// header name of HDR, XHDR, XPAT), the other arguments as sent, joined by single spaces
// ("ARTICLE 2", "OVER 11-20", "ARTICLE <a@b>", "LIST OVERVIEW.FMT"); New and Start normalise its
// keys the same way, so "list overview.fmt" and "mode reader" match too. Drip and Endless are bounded
// by Options.Deadline like every server-side wait: after it the connection is closed.
//
// On a compressed connection (COMPRESS DEFLATE) every fault works on the inflated stream as
// without compression: each write is deflated, sync-flushed and sent in one socket write, so a
// Drip byte or a LineDelay line reaches the client on its own, and a reply cut by
// DropInMultiline or CloseAfter ends at a flush.
//
// Byte-level faults (Split, DropAfterBytes, Trailing, Abort, DropInUpload) are nil by default.
// Split and DropAfterBytes work on the bytes of the whole reply after the other faults, so
// they combine with Override, LongLine and LineDelay (the offsets count from the first byte of
// the reply, status line included); Drip is the one-byte case of Split and wins over it. A
// close by a fault (DropAfterBytes, DropInMultiline, DropInUpload, CloseAfter) is a normal
// close unless Abort is set for the command that was running; note that a normal close with
// unread client data in the server's receive buffer makes the OS send an RST too, as with a
// pipelined or large upload.
//
// POST and IHAVE have two replies. The first (340, 335) takes every fault above; the final one
// (240/441, 235/437) is written by Conn.writeFinal and takes only OverrideFinal,
// DelayFinal, Split, DropAfterBytes, Trailing and Abort (keyed by the command like for the
// first reply, so Split["POST"] splits both; Split offsets and DropAfterBytes count per
// reply, so they cannot target only the final one: use OverrideFinal and DelayFinal for that).
// Trailing["POST"] and Trailing["IHAVE"] also follow the first reply (after the 340 or 335,
// while the client is about to upload) and the 435, 436 and 480 that end IHAVE without an
// article. Delay, Override, OverrideLine, Drip, LineDelay, Endless, LongLine, DropInMultiline
// and OverrideFrom/OverrideTimes do not touch the final reply, as before. TAKETHIS has one reply, which takes all faults, and OverrideFinal and DelayFinal on
// top (OverrideFinal wins over Override; they also hit its 480 and 500 answers). In StoreHandler the article of POST is filed before
// the final reply is built, so an overridden final reply does not undo that.
type Faults struct {
	Delay           map[string]time.Duration // command → sleep before its reply
	CloseAfter      int                      // >0: close the connection after this many commands
	Override        map[string][]string      // command → reply lines written instead of the normal reply
	DropInMultiline map[string]int           // command → close the connection after this many lines of its multi-line reply

	// OverrideLine is Override for one client line: "ARTICLE 2" → {"430 No such article"}
	// answers only that article, e.g. one 430 in a pipeline. It wins over Override.
	OverrideLine map[string][]string
	// Drip writes the reply one byte at a time with this pause between bytes: a slow server
	// that never goes quiet for long, which a per-read timeout does not catch.
	Drip map[string]time.Duration
	// Endless writes the reply without its "." terminator and then filler lines ("<n> endless")
	// until the client closes, the server is closed or the Deadline passes: a never-ending
	// response. The connection is closed after it.
	Endless map[string]bool
	// LongLine inserts one line of that many "x" bytes after the status line of the reply: an
	// overlong line, in a multi-line reply as part of its block.
	LongLine map[string]int
	// LineDelay writes the reply one line at a time with this pause between lines: a slow
	// server on a large reply (OVER of many records), bounded by the Deadline like Drip.
	LineDelay map[string]time.Duration
	// OverrideFrom makes Override and OverrideLine of a command apply only from its N-th use
	// on a connection (counted per connection, 1 = from the first): the reply changes in the
	// middle of a session, e.g. "OVER" → 2 with Override "OVER" → {"480 Authentication
	// required"} (a login that expired) or {"502 Access denied"}.
	OverrideFrom map[string]int
	// OverrideTimes limits Override and OverrideLine of a command to N replies per connection
	// (counted from OverrideFrom on); after them the command gets its normal reply again: e.g.
	// one 480 that a client answers with AUTHINFO and then retries.
	OverrideTimes map[string]int

	// Split writes the reply in pieces (see Split), with a pause between them: a CR and its LF,
	// or "." and its CRLF, in different packets.
	Split map[string]Split
	// DropAfterBytes closes the connection after writing that many bytes of the reply (0 =
	// before writing anything), also inside a status line or a line; a reply of that length or
	// less is written whole. Abort decides how the connection is closed.
	DropAfterBytes map[string]int
	// Abort makes a close caused by a fault of that command abrupt: on plain TCP the
	// connection is reset (SO_LINGER 0, the client reads ECONNRESET), on TLS (also after
	// STARTTLS) the TCP connection is closed without a close_notify alert, so the client sees a
	// truncated stream, not a clean end. The key is the command that was running when
	// DropAfterBytes, DropInMultiline, DropInUpload or CloseAfter closed the connection (for
	// CloseAfter the N-th command); a close by the client or by Close is not affected.
	Abort map[string]bool
	// OverrideFinal replaces the reply that follows the article of POST (240/441), IHAVE
	// (235/437) and TAKETHIS (239/439), with Override for the first reply (340, 335, and the
	// 435/436/480 that ends IHAVE before an article) untouched; empty: the final reply is not
	// sent. For TAKETHIS, whose only reply this is, it also replaces the 480 (not
	// authenticated) and 500 (NoStream) answers. DelayFinal sleeps before it (bounded by the
	// Deadline), after the article was read, with the same TAKETHIS rule. The article is read
	// and handled as usual.
	OverrideFinal map[string][]string
	DelayFinal    map[string]time.Duration
	// DropInUpload closes the connection after the server read that many lines of the incoming
	// dot block of POST, IHAVE or TAKETHIS (0 = before the first), however long the block is;
	// the cut block is not recorded. It applies to every dot block read after the command,
	// also a Script step's ReadDot.
	DropInUpload map[string]int
	// Trailing writes more lines after the reply in a separate write after Gap: data that
	// reaches the client in the next packet, e.g. behind a STARTTLS 382, before the handshake
	// (StoreHandler and PeerHandler write the 382 through the same path). A cut or Endless
	// reply gets none.
	Trailing map[string]Trailing
}

// Split cuts a reply into separate writes.
type Split struct {
	// At are the byte offsets in the reply (status line first, CRLFs included) where a piece
	// ends: {1, 5} writes bytes 0-0, 1-4 and the rest. Offsets outside the reply and repeats
	// are ignored.
	At []int
	// Size, used when At is empty, cuts a piece every Size bytes.
	Size int
	// Gap is the pause after each piece but the last (0: none), bounded by the Deadline like
	// Drip; a client that reads between the pieces sees them as separate reads.
	Gap time.Duration
}

// Trailing is extra data after a reply.
type Trailing struct {
	Lines []string      // written with CRLF in one write
	Gap   time.Duration // pause before it (0: written at once, but as its own write)
}

// clone returns a deep copy of f (nil maps stay nil).
func (f Faults) clone() Faults {
	out := Faults{CloseAfter: f.CloseAfter}
	if f.LineDelay != nil {
		out.LineDelay = make(map[string]time.Duration, len(f.LineDelay))
		for k, v := range f.LineDelay {
			out.LineDelay[k] = v
		}
	}
	if f.OverrideTimes != nil {
		out.OverrideTimes = make(map[string]int, len(f.OverrideTimes))
		for k, v := range f.OverrideTimes {
			out.OverrideTimes[k] = v
		}
	}
	if f.OverrideFrom != nil {
		out.OverrideFrom = make(map[string]int, len(f.OverrideFrom))
		for k, v := range f.OverrideFrom {
			out.OverrideFrom[k] = v
		}
	}
	if f.OverrideLine != nil {
		out.OverrideLine = make(map[string][]string, len(f.OverrideLine))
		for k, v := range f.OverrideLine {
			out.OverrideLine[lineKey(k)] = append([]string(nil), v...)
		}
	}
	if f.Drip != nil {
		out.Drip = make(map[string]time.Duration, len(f.Drip))
		for k, v := range f.Drip {
			out.Drip[k] = v
		}
	}
	if f.Endless != nil {
		out.Endless = make(map[string]bool, len(f.Endless))
		for k, v := range f.Endless {
			out.Endless[k] = v
		}
	}
	if f.LongLine != nil {
		out.LongLine = make(map[string]int, len(f.LongLine))
		for k, v := range f.LongLine {
			out.LongLine[k] = v
		}
	}
	if f.Delay != nil {
		out.Delay = make(map[string]time.Duration, len(f.Delay))
		for k, v := range f.Delay {
			out.Delay[k] = v
		}
	}
	if f.Override != nil {
		out.Override = make(map[string][]string, len(f.Override))
		for k, v := range f.Override {
			out.Override[k] = append([]string(nil), v...)
		}
	}
	if f.DropInMultiline != nil {
		out.DropInMultiline = make(map[string]int, len(f.DropInMultiline))
		for k, v := range f.DropInMultiline {
			out.DropInMultiline[k] = v
		}
	}
	out.Split = cloneMap(f.Split, func(v Split) Split { v.At = append([]int(nil), v.At...); return v })
	out.DropAfterBytes = cloneMap(f.DropAfterBytes, func(v int) int { return v })
	out.Abort = cloneMap(f.Abort, func(v bool) bool { return v })
	out.OverrideFinal = cloneMap(f.OverrideFinal, func(v []string) []string { return append([]string(nil), v...) })
	out.DelayFinal = cloneMap(f.DelayFinal, func(v time.Duration) time.Duration { return v })
	out.DropInUpload = cloneMap(f.DropInUpload, func(v int) int { return v })
	out.Trailing = cloneMap(f.Trailing, func(v Trailing) Trailing { v.Lines = append([]string(nil), v.Lines...); return v })
	return out
}

// cloneMap copies m (nil stays nil), each value through cp.
func cloneMap[V any](m map[string]V, cp func(V) V) map[string]V {
	if m == nil {
		return nil
	}
	out := make(map[string]V, len(m))
	for k, v := range m {
		out[k] = cp(v)
	}
	return out
}

// storeHandler builds the handler of Store mode (Options.Store set, Handler nil) once per
// Server. It is set by storehandler.go; while it is nil, Store mode only records lines (like
// NoGreeting without Handler, but after the greeting). The handler applies the server's Faults
// through Conn.writeReply and Conn.closeDue.
var storeHandler func(*Store, StoreOptions) func(*Conn)

// Server is a fake NNTP server: scripted, handler-driven or stateful. Create it with New or Start.
type Server struct {
	host string // listen IP, e.g. "127.0.0.1"
	port int

	tb        testing.TB // nil for Start
	o         Options
	deadline  time.Duration
	re        []*regexp.Regexp // compiled Script expectations; nil = any line
	handler   func(*Conn)      // Options.Handler, or the store handler
	ln        net.Listener
	done      chan struct{} // closed by Close
	wg        sync.WaitGroup
	closeOnce sync.Once

	mu          sync.Mutex
	closed      bool
	conns       map[net.Conn]struct{}
	lines       []string
	lineConn    []int // Conn.ID of each entry of lines
	articles    [][]string
	articlesRaw [][]byte
	mismatches  []string
	notes       []string
	counts      map[string]int
	accepted    int
	open        int
	maxOpen     int                         // the most connections open at once (Open's peak)
	served      int                         // connections that counted in Open (not rejected by MaxConns)
	tlsNames    []string                    // SNI of every ClientHello (TLSServerNames)
	tlsOK       int                         // completed TLS handshakes
	tlsFailed   int                         // failed TLS handshakes
	dribbles    []Dribble                   // TLSDribble handshakes
	tlsHooked   map[*tls.Config]*tls.Config // hookedTLS cache
	tlsClosed   int                         // STARTTLS upgrades closed at once (StartTLSOptions.CloseAfterHandshake)
}

// New listens on o.Addr, serves every connection in its own goroutine and registers
// tb.Cleanup(s.Close). A listen error or a bad Step.Expect fails tb.
func New(tb testing.TB, o Options) *Server {
	tb.Helper()
	s, err := start(tb, o)
	if err != nil {
		tb.Fatalf("fakeserver: %v", err)
	}
	tb.Cleanup(s.Close)
	return s
}

// Start is New without a testing dependency (for a CLI): the caller calls Close.
func Start(o Options) (*Server, error) {
	return start(nil, o)
}

// peerOptions returns o as a peer server needs it: Handler = PeerHandler(po), and NoGreeting
// set when po holds or delays the greeting (HoldGreeting, GreetingDelay), because the handler
// then writes Options.Greeting itself. po nil means &PeerOptions{}. A Handler already in o is
// an error: the peer is the handler.
func peerOptions(o Options, po *PeerOptions) (Options, error) {
	if o.Handler != nil {
		return o, fmt.Errorf("NewPeer/StartPeer: Options.Handler is set, the peer is the handler")
	}
	if po == nil {
		po = &PeerOptions{}
	}
	o.Handler = PeerHandler(po)
	if po.HoldGreeting != nil || po.GreetingDelay > 0 {
		o.NoGreeting = true
	}
	return o, nil
}

// NewPeer is New for a transit peer: it sets Options.Handler to PeerHandler(po) and, when po
// has HoldGreeting or GreetingDelay, Options.NoGreeting too (the handler writes the greeting
// itself then), so the two cannot be set apart by mistake. po nil means &PeerOptions{}. An
// o.Handler already set fails tb. Everything else of o (Greeting, TLS, Faults, Deadline,
// MaxConns ...) applies as for New.
func NewPeer(tb testing.TB, o Options, po *PeerOptions) *Server {
	tb.Helper()
	o, err := peerOptions(o, po)
	if err != nil {
		tb.Fatalf("fakeserver: %v", err)
	}
	return New(tb, o)
}

// StartPeer is NewPeer without a testing dependency (for a CLI): the caller calls Close.
func StartPeer(o Options, po *PeerOptions) (*Server, error) {
	o, err := peerOptions(o, po)
	if err != nil {
		return nil, err
	}
	return Start(o)
}

// start listens and starts the accept loop; tb (nil for Start) is kept for Close's report.
func start(tb testing.TB, o Options) (*Server, error) {
	if o.Addr == "" {
		o.Addr = "127.0.0.1:0"
	}
	if o.Greeting == "" {
		o.Greeting = DefaultGreeting
		if o.Store != nil && o.Handler == nil && o.StoreOpts.ReaderOnly {
			o.Greeting = DefaultGreetingNoPost
		}
	}
	s := &Server{
		tb:       tb,
		o:        o,
		deadline: o.Deadline,
		done:     make(chan struct{}),
		conns:    make(map[net.Conn]struct{}),
		counts:   make(map[string]int),
	}
	if s.deadline <= 0 {
		s.deadline = testkit.Deadline()
	}
	s.o.Faults = o.Faults.clone()
	for i, st := range o.Script {
		if st.Expect == "" {
			s.re = append(s.re, nil)
			continue
		}
		re, err := regexp.Compile("^(?:" + st.Expect + ")$")
		if err != nil {
			return nil, fmt.Errorf("step %d: bad Expect %q: %w", i, st.Expect, err)
		}
		s.re = append(s.re, re)
	}
	switch {
	case o.Handler != nil:
		s.handler = o.Handler
	case o.Store != nil && storeHandler != nil:
		s.handler = storeHandler(o.Store, o.StoreOpts)
	}
	ln, err := net.Listen("tcp", o.Addr)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", o.Addr, err)
	}
	tcp, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, fmt.Errorf("unexpected listener address %v", ln.Addr())
	}
	s.ln = ln
	s.host = tcp.IP.String()
	s.port = tcp.Port
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		c, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.done:
				return // listener closed by Close
			default:
			}
			time.Sleep(10 * time.Millisecond) // transient accept error: retry
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = c.Close()
			return
		}
		s.accepted++
		id := s.accepted
		if s.o.MaxConns > 0 && s.open >= s.o.MaxConns {
			s.wg.Add(1)
			s.mu.Unlock()
			go s.reject(c)
			continue
		}
		s.conns[c] = struct{}{}
		s.open++
		s.served++
		s.maxOpen = max(s.maxOpen, s.open)
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serve(c, id)
	}
}

// reject answers a connection above MaxConns with MaxConnsGreeting and closes it.
func (s *Server) reject(raw net.Conn) {
	defer s.wg.Done()
	defer raw.Close()
	_ = raw.SetDeadline(time.Now().Add(s.deadline)) // a TLS handshake reads too
	if s.o.TLS != nil {
		tc, err := s.tlsHandshake(raw, s.o.TLS) // counted like every handshake
		if err != nil {
			return
		}
		_ = tc.SetDeadline(time.Now().Add(s.deadline))
		defer tc.Close()
		raw = tc
	}
	g := s.o.MaxConnsGreeting
	if g == "" {
		g = "502 Too many connections"
	}
	_, _ = io.WriteString(raw, g+"\r\n")
}

func (s *Server) serve(raw net.Conn, id int) {
	defer s.wg.Done()
	c := &Conn{s: s, raw: raw, conn: raw, id: id}
	defer c.finish()
	if s.o.RawStall {
		buf := make([]byte, 4096)
		for {
			if _, err := raw.Read(buf); err != nil {
				return
			}
		}
	}
	if s.o.TLS != nil {
		tc, err := s.tlsHandshake(raw, s.o.TLS)
		if err != nil {
			return
		}
		c.conn, c.tls = tc, tc
	}
	c.r = newReader(c.conn)
	if !s.o.NoGreeting {
		if err := c.WriteLines(s.o.Greeting); err != nil {
			return
		}
	} else if s.o.Handler == nil {
		c.drain()
		return
	}
	switch {
	case s.handler != nil:
		s.handler(c)
	case s.o.Store != nil:
		c.drain() // no store handler linked in: record only
	default:
		s.runScript(c)
	}
}

func (s *Server) runScript(c *Conn) {
	for i := 0; i < len(s.o.Script); {
		st := s.o.Script[i]
		line, err := c.ReadLine()
		if err != nil {
			return
		}
		if re := s.re[i]; re != nil && !re.MatchString(line) {
			s.mu.Lock()
			s.mismatches = append(s.mismatches, line)
			s.mu.Unlock()
			if err := c.WriteLines("500 fakeserver: unexpected " + line); err != nil {
				return
			}
			if c.closeDue() {
				return
			}
			continue
		}
		if st.ReadDot {
			if _, err := c.ReadDotBlock(); err != nil {
				return
			}
		}
		if st.Delay > 0 && !c.sleep(st.Delay) {
			return
		}
		c.shape, c.shapeStep = st.CompressShape, st.Compress
		ok := c.writeReply(line, st.Reply...)
		c.shapeStep = false
		if !ok {
			return
		}
		if st.Compress && !c.Compressed() && c.startCompress(false, st.CompressShape) != nil {
			return
		}
		if st.Hang {
			c.drain()
			return
		}
		if st.CloseAfter || c.closeDue() {
			return
		}
		i++
	}
	for {
		if _, err := c.ReadLine(); err != nil {
			return
		}
		if c.closeDue() {
			return
		}
	}
}

// Addr returns the listen address as "host:port".
func (s *Server) Addr() string { return net.JoinHostPort(s.host, strconv.Itoa(s.port)) }

// Host returns the listen IP, e.g. "127.0.0.1".
func (s *Server) Host() string { return s.host }

// Port returns the listen port.
func (s *Server) Port() int { return s.port }

// Lines returns every client line (CRLF stripped) in arrival order, all connections.
// Payload lines read by ReadDotBlock are not included (see Articles).
func (s *Server) Lines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lines...)
}

// LinesOf returns the client lines of connection conn (Conn.ID, the accept order from 1) as
// Lines() has them, in order.
func (s *Server) LinesOf(conn int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for i, l := range s.lines {
		if s.lineConn[i] == conn {
			out = append(out, l)
		}
	}
	return out
}

// RangeCmd is a LISTGROUP, OVER, XOVER, HDR or XHDR line the client sent, parsed (Ranges).
type RangeCmd struct {
	Index int    // position in Lines()
	Conn  int    // Conn.ID
	Cmd   string // upper-cased command
	Group string // LISTGROUP's group, "" otherwise
	Field string // HDR's or XHDR's header name, "" otherwise
	Range string // the range argument as sent, "" when there is none
	Low   int64  // "a-b", "a-" and "a" give Low a; 0 for a message-id or an unparsable Range
	High  int64  // "a-b" gives b, "a" gives a; 0 when Open, for a message-id or an unparsable Range
	Open  bool   // "a-": no upper end
}

// Ranges returns the LISTGROUP, OVER, XOVER, HDR and XHDR lines (any case) at or after index
// from of Lines(), parsed. A test takes len(Lines()) before a step and passes it as from.
func (s *Server) Ranges(from int) []RangeCmd {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []RangeCmd
	for i := max(from, 0); i < len(s.lines); i++ {
		f := strings.Fields(s.lines[i])
		if len(f) == 0 {
			continue
		}
		r := RangeCmd{Index: i, Conn: s.lineConn[i], Cmd: strings.ToUpper(f[0])}
		args := f[1:]
		switch r.Cmd {
		case "LISTGROUP":
			if len(args) > 0 {
				r.Group, args = args[0], args[1:]
			}
		case "HDR", "XHDR":
			if len(args) > 0 {
				r.Field, args = args[0], args[1:]
			}
		case "OVER", "XOVER":
		default:
			continue
		}
		if len(args) > 0 {
			r.Range = args[0]
			lo, hi, dash := strings.Cut(r.Range, "-")
			l, errL := strconv.ParseInt(lo, 10, 64)
			h, errH := strconv.ParseInt(hi, 10, 64)
			switch {
			case errL != nil:
			case !dash:
				r.Low, r.High = l, l
			case hi == "":
				r.Low, r.Open = l, true
			case errH == nil:
				r.Low, r.High = l, h
			}
		}
		out = append(out, r)
	}
	return out
}

// Articles returns every dot block as raw wire lines (still dot-stuffed, without the "."
// terminator), in arrival order.
func (s *Server) Articles() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]string, len(s.articles))
	for i, a := range s.articles {
		out[i] = append([]string{}, a...)
	}
	return out
}

// ArticlesRaw returns every dot block as the client wrote it, in the order of Articles(): the
// exact bytes between the command and the "." terminator line, still dot-stuffed, CRLF (or
// whatever line end the client sent) and every other byte intact, so a test can check the feed
// byte for byte; article.ParseDotBlock takes an element as it is (it un-stuffs, nothing else).
// An empty block gives an empty, non-nil slice.
func (s *Server) ArticlesRaw() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]byte, len(s.articlesRaw))
	for i, a := range s.articlesRaw {
		out[i] = append([]byte{}, a...)
	}
	return out
}

// Mismatches returns the client lines that did not match the current step's Expect.
func (s *Server) Mismatches() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.mismatches...)
}

// note records something the server ran into itself (a client line over Options.MaxLine, a
// dot block over Options.MaxBlock).
func (s *Server) note(format string, a ...any) {
	s.mu.Lock()
	s.notes = append(s.notes, fmt.Sprintf(format, a...))
	s.mu.Unlock()
}

// Notes returns what the server ran into itself, in order: a client line over Options.MaxLine
// or a dot block over Options.MaxBlock (the connection was closed). Empty for a client that
// stayed within the caps.
func (s *Server) Notes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.notes...)
}

// Accepted returns the number of accepted connections.
func (s *Server) Accepted() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accepted
}

// Open returns the connections whose server-side read has not seen EOF/error (and that the
// server has not closed itself).
func (s *Server) Open() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open
}

// Closed returns how many connections have ended on the server side: the client closed (or
// aborted) and the server read EOF or an error, or the server dropped it. It is the connections
// that counted in Open and are gone from it, so a test that waits for Closed() == n cannot pass
// before the connection was accepted, as Open() == 0 can right after a dial. Connections
// rejected by MaxConns are not counted. With RawStall this tells that a client which gave up
// (a cancelled dial, a timed-out TLS handshake or SOCKS exchange) closed its socket.
func (s *Server) Closed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.served - s.open
}

// WaitClosed polls Closed every 10 ms until it is at least n; tb.Fatalf after d (raised to the
// server's Deadline, as for WaitOpen).
func (s *Server) WaitClosed(tb testing.TB, n int, d time.Duration) {
	tb.Helper()
	d = max(d, s.deadline)
	deadline := time.Now().Add(d)
	for {
		got := s.Closed()
		if got >= n {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("fakeserver: Closed() = %d, want at least %d within %v", got, n, d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// MaxOpen returns the most connections that were open at the same time (the peak of Open since
// the start): e.g. whether a client kept to its limit of parallel connections. Connections
// rejected by Options.MaxConns do not count.
func (s *Server) MaxOpen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxOpen
}

// Count returns how many client lines read through Conn.ReadLine started with cmd (compared
// upper-cased), in all modes and on all connections.
func (s *Server) Count(cmd string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[command(cmd)]
}

// Counts returns a copy of every command count: upper-cased first word of each client line
// read through Conn.ReadLine ("" for a blank line) → number of lines.
func (s *Server) Counts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.counts))
	for k, v := range s.counts {
		out[k] = v
	}
	return out
}

// WaitOpen polls Open every 10 ms until it equals n; tb.Fatalf after d. d is raised to the
// server's Deadline: every caller waits for an expected state, so d is only a hang guard.
func (s *Server) WaitOpen(tb testing.TB, n int, d time.Duration) {
	tb.Helper()
	d = max(d, s.deadline)
	deadline := time.Now().Add(d)
	for {
		got := s.Open()
		if got == n {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("fakeserver: Open() = %d, want %d within %v", got, n, d)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// WaitLines polls Lines every 10 ms until it equals want (nil and empty are equal); tb.Fatalf
// after the server's Deadline.
func (s *Server) WaitLines(tb testing.TB, want []string) {
	tb.Helper()
	deadline := time.Now().Add(s.deadline)
	for {
		got := s.Lines()
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("fakeserver: Lines() = %q, want %q", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Close closes the listener and every connection and waits up to the server's Deadline for the
// accept and connection goroutines (a Handler that blocks elsewhere is reported to the tb of
// New; Start servers just return). Safe to call more than once.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.done)
		_ = s.ln.Close()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		waited := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(waited)
		}()
		tm := time.NewTimer(s.deadline)
		defer tm.Stop()
		select {
		case <-waited:
		case <-tm.C:
			if s.tb != nil {
				s.tb.Errorf("fakeserver: connection goroutines still running %v after Close", s.deadline)
			}
		}
	})
}
