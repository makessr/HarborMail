package server

import (
	"bytes"
	"log"
	"net"
	"strings"
	"testing"
)

func captureProtocolLog(t *testing.T, run func()) string {
	t.Helper()
	var out bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&out)
	defer log.SetOutput(previous)
	run()
	return out.String()
}

func testPeer(t *testing.T) net.Addr {
	t.Helper()
	return &net.TCPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 14300}
}

func TestProtocolSessionSummaryDisabledByDefault(t *testing.T) {
	t.Setenv(protocolLogEnv, "")
	summary := newProtocolSessionSummary("imap", testPeer(t))
	if summary != nil {
		t.Fatal("session summary must stay off without an explicit switch")
	}
	output := captureProtocolLog(t, func() {
		summary.observeIMAPBytes([]byte("a1 CAPABILITY\r\n"))
		summary.observePOP3("STAT")
		summary.finish(nil)
	})
	if output != "" {
		t.Fatalf("disabled summary wrote %q", output)
	}
}

func TestProtocolSessionSummaryCountsIMAPCommands(t *testing.T) {
	t.Setenv(protocolLogEnv, "1")
	summary := newProtocolSessionSummary("imap", testPeer(t))
	output := captureProtocolLog(t, func() {
		// Chunks split a line and carry TLS handshake bytes, which must be dropped.
		summary.observeIMAPBytes([]byte{0x16, 0x03, 0x01, 0x00, 0xa5, 0x01, 0x00})
		summary.observeIMAPBytes([]byte("a1 AUTHENTICATE PLAIN\r\n"))
		summary.observeIMAPBytes([]byte("AGFub24AYmFk\r\n"))
		summary.observeIMAPBytes([]byte("a2 CAPA"))
		summary.observeIMAPBytes([]byte("BILITY\r\nb1 LIST \"\" \"*\"\r\n"))
		summary.observeIMAPBytes([]byte("c1 LOGOUT\r\n"))
		summary.finish(nil)
	})
	for _, want := range []string{
		"protocol imap session from 192.0.2.10:14300",
		"4 commands",
		"AUTHENTICATE=1 CAPABILITY=1 LIST=1 LOGOUT=1",
		"ended logout",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("summary %q does not contain %q", output, want)
		}
	}
	if strings.Contains(output, "AGFub24") || strings.Contains(output, "PLAIN") {
		t.Fatalf("summary leaked a SASL payload or argument: %q", output)
	}
}

func TestProtocolSessionSummaryIgnoresLiteralsAndUnknownCommands(t *testing.T) {
	t.Setenv(protocolLogEnv, "1")
	summary := newProtocolSessionSummary("imap", testPeer(t))
	output := captureProtocolLog(t, func() {
		summary.observeIMAPBytes([]byte("a1 APPEND Drafts {11}\r\n"))
		summary.observeIMAPBytes([]byte("hello world\r\n"))
		summary.observeIMAPBytes([]byte("a2 XTRACOMMAND\r\n"))
		summary.finish(nil)
	})
	if !strings.Contains(output, "1 commands (APPEND=1)") {
		t.Fatalf("literal payload or unknown command was counted: %q", output)
	}
}

func TestProtocolSessionSummaryCountsPOP3Commands(t *testing.T) {
	t.Setenv(protocolLogEnv, "1")
	summary := newProtocolSessionSummary("pop3", testPeer(t))
	output := captureProtocolLog(t, func() {
		summary.observePOP3("USER")
		summary.observePOP3("PASS")
		summary.observePOP3("STAT")
		summary.observePOP3("SECRET")
		summary.finish(nil)
	})
	for _, want := range []string{"protocol pop3 session", "3 commands", "PASS=1 STAT=1 USER=1", "ended disconnected"} {
		if !strings.Contains(output, want) {
			t.Fatalf("summary %q does not contain %q", output, want)
		}
	}
}

func TestProtocolSessionSummaryLogsOnce(t *testing.T) {
	t.Setenv(protocolLogEnv, "1")
	summary := newProtocolSessionSummary("imap", testPeer(t))
	output := captureProtocolLog(t, func() {
		summary.observeIMAPBytes([]byte("a1 NOOP\r\n"))
		summary.finish(nil)
		summary.finish(nil)
	})
	if strings.Count(output, "protocol imap session") != 1 {
		t.Fatalf("summary was logged more than once: %q", output)
	}
}
