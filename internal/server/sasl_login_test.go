package server

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/server"
	"golang.org/x/crypto/bcrypt"
)

func TestSASLLoginExchange(t *testing.T) {
	var gotUser, gotPassword string
	s := newLoginServer(func(username, password string) error {
		gotUser, gotPassword = username, password
		return nil
	})
	challenge, done, err := s.Next(nil)
	if err != nil || done || string(challenge) != "Username:" {
		t.Fatalf("first step = %q, %v, %v; want Username: challenge", challenge, done, err)
	}
	challenge, done, err = s.Next([]byte("user@harbor.test"))
	if err != nil || done || string(challenge) != "Password:" {
		t.Fatalf("second step = %q, %v, %v; want Password: challenge", challenge, done, err)
	}
	challenge, done, err = s.Next([]byte("test-password"))
	if err != nil || !done || challenge != nil {
		t.Fatalf("last step = %q, %v, %v; want done", challenge, done, err)
	}
	if gotUser != "user@harbor.test" || gotPassword != "test-password" {
		t.Fatalf("authenticator saw %q/%q", gotUser, gotPassword)
	}
}

func TestSASLLoginInitialResponse(t *testing.T) {
	s := newLoginServer(func(string, string) error { return nil })
	challenge, done, err := s.Next([]byte("user@harbor.test"))
	if err != nil || done || string(challenge) != "Password:" {
		t.Fatalf("initial response step = %q, %v, %v; want Password: challenge", challenge, done, err)
	}
}

func TestSASLLoginFailure(t *testing.T) {
	s := newLoginServer(func(string, string) error { return backendError{} })
	if _, _, err := s.Next(nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Next([]byte("user")); err != nil {
		t.Fatal(err)
	}
	if _, done, err := s.Next([]byte("wrong")); err == nil || done {
		t.Fatalf("bad password = done %v, err %v; want failure", done, err)
	}
}

type backendError struct{}

func (backendError) Error() string { return "invalid credentials" }

func TestSubmissionOffersLogin(t *testing.T) {
	mechanisms := (&submission{}).AuthMechanisms()
	if !contains(mechanisms, "PLAIN") || !contains(mechanisms, "LOGIN") {
		t.Fatalf("mechanisms = %v; want PLAIN and LOGIN", mechanisms)
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if strings.EqualFold(value, want) {
			return true
		}
	}
	return false
}

func TestIMAPAuthenticateLogin(t *testing.T) {
	const owner = "user@harbor.test"
	db, err := openDB("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hash, err := bcrypt.GenerateFromPassword([]byte("test-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a := &app{db: db, accounts: map[string][]byte{owner: hash}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	backend := imapBackend{app: a}
	service := server.New(backend)
	service.AllowInsecureAuth = true
	enableIMAPLogin(service, backend)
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
	readLine := func() string {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimRight(line, "\r\n")
	}
	waitFor := func(prefix string) string {
		t.Helper()
		for {
			line := readLine()
			if strings.HasPrefix(line, prefix) {
				return line
			}
		}
	}
	send := func(command string) {
		t.Helper()
		if _, err := fmt.Fprint(conn, command+"\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	waitFor("* OK")
	send("A1 CAPABILITY")
	if line := waitFor("* CAPABILITY"); !strings.Contains(line, "AUTH=LOGIN") {
		t.Fatalf("capability = %q; want AUTH=LOGIN", line)
	}
	waitFor("A1 OK")
	send("A2 AUTHENTICATE LOGIN")
	waitFor("+ ")
	send(base64.StdEncoding.EncodeToString([]byte(owner)))
	waitFor("+ ")
	send(base64.StdEncoding.EncodeToString([]byte("wrong-password")))
	if line := waitFor("A2 "); !strings.HasPrefix(line, "A2 NO") {
		t.Fatalf("bad password = %q; want A2 NO", line)
	}
	send("A3 AUTHENTICATE LOGIN")
	waitFor("+ ")
	send(base64.StdEncoding.EncodeToString([]byte(owner)))
	waitFor("+ ")
	send(base64.StdEncoding.EncodeToString([]byte("test-password")))
	waitFor("A3 OK")
	send("A4 SELECT INBOX")
	waitFor("* 0 EXISTS")
	waitFor("A4 OK")
}
