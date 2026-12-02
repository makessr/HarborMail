package server

import (
	"bufio"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/server"
	"golang.org/x/crypto/bcrypt"
)

func TestIMAPMetadataExtensions(t *testing.T) {
	const owner = "user@harbor.test"
	const password = "test-password"
	db, err := openDB("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{db: db, accounts: map[string][]byte{owner: hash}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	service := server.New(imapBackend{app: a})
	service.AllowInsecureAuth = true
	enableHarborIMAPCommands(service)
	go func() { _ = service.Serve(listener) }()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	// exchange sends one command and returns every response line up to its tag.
	exchange := func(tag, command string) []string {
		t.Helper()
		if _, err := fmt.Fprint(conn, tag+" "+command+"\r\n"); err != nil {
			t.Fatal(err)
		}
		var transcript []string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("reading %q response: %v, responses: %q", command, err, transcript)
			}
			line = strings.TrimRight(line, "\r\n")
			transcript = append(transcript, line)
			if strings.HasPrefix(line, tag+" ") {
				return transcript
			}
		}
	}
	expect := func(transcript []string, want string) {
		t.Helper()
		for _, line := range transcript {
			if line == want {
				return
			}
		}
		t.Fatalf("response %q does not contain %q", transcript, want)
	}

	caps := exchange("a1", "CAPABILITY")
	for _, want := range []string{"NAMESPACE", "ID", "ENABLE"} {
		found := false
		for _, line := range caps {
			if strings.HasPrefix(line, "* CAPABILITY") && strings.Contains(" "+line+" ", " "+want+" ") {
				found = true
			}
		}
		if !found {
			t.Fatalf("CAPABILITY %q does not advertise %s", caps, want)
		}
	}

	// NAMESPACE needs an authenticated session; a strict client asks after login.
	if transcript := exchange("a2", "NAMESPACE"); !strings.HasPrefix(transcript[len(transcript)-1], "a2 NO") {
		t.Fatalf("NAMESPACE before login: %q", transcript)
	}
	if transcript := exchange("a3", "LOGIN "+owner+" "+password); !strings.HasPrefix(transcript[len(transcript)-1], "a3 OK") {
		t.Fatalf("LOGIN failed: %q", transcript)
	}

	namespace := exchange("b1", "NAMESPACE")
	expect(namespace, `* NAMESPACE (("" "/")) NIL NIL`)
	if !strings.HasPrefix(namespace[len(namespace)-1], "b1 OK") {
		t.Fatalf("NAMESPACE status: %q", namespace)
	}

	identity := exchange("b2", `ID ("name" "Outlook" "version" "1.0")`)
	expect(identity, `* ID ("name" "Harbor Mail" "version" "dev" "vendor" "Harbor Mail")`)

	enabled := exchange("b3", "ENABLE CONDSTORE QRESYNC")
	expect(enabled, "* ENABLED")
	if !strings.HasPrefix(enabled[len(enabled)-1], "b3 OK") {
		t.Fatalf("ENABLE status: %q", enabled)
	}
	if transcript := exchange("b4", "ID"); len(transcript) != 2 {
		// A bare ID is legal and must still receive the server identity.
		t.Fatalf("bare ID: %q", transcript)
	}
}
