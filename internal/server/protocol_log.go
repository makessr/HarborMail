package server

import (
	"fmt"
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// Protocol session summaries answer "what did this client actually send?" when a
// mail client fails in a way the login audit cannot explain: the audit only
// records whether a credential was accepted, not whether the client went on to
// list folders, select a mailbox, or disconnect straight after authentication.
//
// A summary is one log line per connection: protocol, peer, duration, the count
// per command, and how the session ended. It deliberately omits arguments and
// continuation payloads, so SASL responses, passwords, search terms, subjects,
// and message content never reach the log. The switch stays off by default
// because a summary per connection is noise unless a client is being debugged.
const protocolLogEnv = "HARBOR_PROTOCOL_LOG"

var imapSessionVerbs = map[string]bool{
	"CAPABILITY": true, "NOOP": true, "LOGOUT": true, "STARTTLS": true,
	"AUTHENTICATE": true, "LOGIN": true, "IDLE": true, "DONE": true,
	"SELECT": true, "EXAMINE": true, "CREATE": true, "DELETE": true,
	"RENAME": true, "SUBSCRIBE": true, "UNSUBSCRIBE": true, "LIST": true,
	"LSUB": true, "STATUS": true, "APPEND": true, "CHECK": true, "CLOSE": true,
	"EXPUNGE": true, "SEARCH": true, "FETCH": true, "STORE": true, "COPY": true,
	"MOVE": true, "UID": true, "ENABLE": true, "NAMESPACE": true, "ID": true,
	"SORT": true, "THREAD": true, "CONVERT": true, "GETQUOTA": true,
	"SETQUOTA": true, "XLIST": true, "UNSELECT": true, "NOTIFY": true,
}

var pop3SessionVerbs = map[string]bool{
	"CAPA": true, "NOOP": true, "QUIT": true, "USER": true, "PASS": true,
	"RSET": true, "STAT": true, "LIST": true, "UIDL": true, "DELE": true,
	"RETR": true, "TOP": true, "APOP": true, "AUTH": true, "STLS": true,
}

func protocolLogEnabled() bool {
	return env(protocolLogEnv, "") == "1"
}

// newProtocolSessionSummary returns nil when session summaries are disabled so
// callers can record observations without checking the switch themselves.
func newProtocolSessionSummary(protocol string, peer net.Addr) *protocolSessionSummary {
	if !protocolLogEnabled() {
		return nil
	}
	from := "unknown"
	if peer != nil {
		from = peer.String()
	}
	return &protocolSessionSummary{protocol: protocol, peer: from, started: time.Now(), counts: map[string]int{}}
}

type protocolSessionSummary struct {
	protocol string
	peer     string
	started  time.Time

	mu       sync.Mutex
	counts   map[string]int
	commands int
	last     string
	ended    bool
	line     []byte
}

// observeIMAPBytes consumes client bytes read below TLS. Ciphertext from the TLS
// handshake is not ASCII, so only printable lines are considered; a client that
// starts sending commands has finished the handshake.
func (s *protocolSessionSummary) observeIMAPBytes(chunk []byte) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range chunk {
		switch {
		case b == '\n':
			s.observeIMAPLine(s.line)
			s.line = s.line[:0]
		case b == '\r':
		case b < 0x20 || b > 0x7e:
			// Ciphertext or literal payload: drop the partial line.
			s.line = s.line[:0]
		case len(s.line) < 512:
			s.line = append(s.line, b)
		default:
			s.line = s.line[:0]
		}
	}
}

// observeIMAPLine counts the command of a client line, which is shaped
// "<tag> <COMMAND> [arguments...]". Continuation payloads have no tag and are
// ignored, so SASL responses and literals are never recorded.
func (s *protocolSessionSummary) observeIMAPLine(line []byte) {
	fields := strings.Fields(string(line))
	if len(fields) < 2 || len(fields[0]) > 32 {
		return
	}
	verb := strings.ToUpper(fields[1])
	if !imapSessionVerbs[verb] {
		return
	}
	s.count(verb)
}

func (s *protocolSessionSummary) observePOP3(verb string) {
	if s == nil || !pop3SessionVerbs[verb] {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.count(verb)
}

func (s *protocolSessionSummary) count(verb string) {
	s.counts[verb]++
	s.commands++
	s.last = verb
}

func (s *protocolSessionSummary) finish(err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	commands, last := s.commands, s.last
	verbs := make([]string, 0, len(s.counts))
	for verb := range s.counts {
		verbs = append(verbs, verb)
	}
	counts := make([]string, 0, len(verbs))
	sort.Strings(verbs)
	for _, verb := range verbs {
		counts = append(counts, fmt.Sprintf("%s=%d", verb, s.counts[verb]))
	}
	s.mu.Unlock()

	commandText := strings.Join(counts, " ")
	if commandText == "" {
		commandText = "none"
	}
	outcome := "disconnected"
	switch {
	case last == "LOGOUT" || last == "QUIT":
		outcome = "logout"
	case err != nil:
		outcome = "error"
	}
	duration := time.Since(s.started).Round(10 * time.Millisecond)
	log.Printf("protocol %s session from %s: %d commands (%s) in %s, ended %s",
		s.protocol, s.peer, commands, commandText, duration, outcome)
}

// summaryListener wraps a listener that already completes TLS on Accept, so the
// IMAP server reads decrypted client bytes. Wrapping the connection hides
// *tls.Conn from go-imap, which then cannot tell the session is encrypted, so
// listenIMAPS also relaxes the insecure-auth check on this TLS-only port.
type summaryListener struct {
	net.Listener
}

func (l *summaryListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &summaryConn{Conn: conn, summary: newProtocolSessionSummary("imap", conn.RemoteAddr())}, nil
}

type summaryConn struct {
	net.Conn
	summary *protocolSessionSummary
}

func (c *summaryConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.summary.observeIMAPBytes(p[:n])
	}
	return n, err
}

func (c *summaryConn) Close() error {
	c.summary.finish(nil)
	return c.Conn.Close()
}
