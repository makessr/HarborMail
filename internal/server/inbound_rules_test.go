package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeInboundRule(t *testing.T) {
	cases := []struct {
		patternType, pattern, action string
		wantType, wantPattern        string
		wantErr                      bool
	}{
		{"address", "Spam@Example.test", "block", "address", "spam@example.test", false},
		{"domain", "Example.test.", "allow", "domain", "example.test", false},
		{"ip", "203.0.113.10", "block", "ip", "203.0.113.10", false},
		{"address", "not-an-address", "block", "", "", true},
		{"domain", "bad_domain", "allow", "", "", true},
		{"ip", "999.1.1.1", "block", "", "", true},
		{"address", "spam@example.test", "drop", "", "", true},
		{"subject", "spam@example.test", "block", "", "", true},
	}
	for _, test := range cases {
		patternType, pattern, err := normalizeInboundRule(test.patternType, test.pattern, test.action)
		if test.wantErr {
			if err == nil {
				t.Fatalf("%s/%s: expected an error", test.patternType, test.pattern)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s/%s: %v", test.patternType, test.pattern, err)
		}
		if patternType != test.wantType || pattern != test.wantPattern {
			t.Fatalf("%s/%s normalized to %s/%s", test.patternType, test.pattern, patternType, pattern)
		}
	}
}

func TestInboundRuleDecisionPrefersAllow(t *testing.T) {
	a := alertTestApp(t)
	ctx := context.Background()
	for _, rule := range []struct{ kind, pattern, action string }{
		{"domain", "spam.test", "block"},
		{"address", "friend@spam.test", "allow"},
		{"ip", "203.0.113.9", "block"},
	} {
		patternType, pattern, err := normalizeInboundRule(rule.kind, rule.pattern, rule.action)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.db.Exec(`INSERT INTO inbound_rules(pattern_type,pattern,action,note,created_at,created_by)
			VALUES(?,?,?,'',1,'admin@harbor.test')`, patternType, pattern, rule.action); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct{ sender, peer, want string }{
		{"someone@spam.test", "198.51.100.1", inboundRuleBlock},
		{"friend@spam.test", "198.51.100.1", inboundRuleAllow},
		{"someone@ok.test", "203.0.113.9", inboundRuleBlock},
		{"someone@ok.test", "198.51.100.1", ""},
		{"", "", ""},
	}
	for _, test := range cases {
		got, err := a.inboundRuleDecision(ctx, test.sender, test.peer)
		if err != nil {
			t.Fatal(err)
		}
		if got != test.want {
			t.Fatalf("sender %q peer %q: got %q, want %q", test.sender, test.peer, got, test.want)
		}
	}
}

func inboundRuleScanner(t *testing.T) *rspamdScanner {
	t.Helper()
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"action":"reject"}`))
	}))
	t.Cleanup(worker.Close)
	scanner, err := newRspamdScanner(worker.URL + "/checkv2")
	if err != nil {
		t.Fatal(err)
	}
	return scanner
}

func TestInboundRulesGateTheScanner(t *testing.T) {
	const owner = "inbox@harbor.test"
	a := alertTestApp(t)
	a.accounts = map[string][]byte{owner: nil}
	a.spamScanner = inboundRuleScanner(t)
	raw := "Subject: rule probe\r\n\r\nBody\r\n"
	deliver := func(sender string) error {
		session := &delivery{app: a, sender: sender,
			recipients: []mailDestination{{address: owner, owner: owner}}}
		return session.Data(strings.NewReader(raw))
	}

	// Without a rule the scanner verdict lands the message in junk.
	if err := deliver("sender@example.test"); err != nil {
		t.Fatalf("unruled delivery failed: %v", err)
	}

	if _, err := a.db.Exec(`INSERT INTO inbound_rules(pattern_type,pattern,action,note,created_at,created_by)
		VALUES('address','sender@example.test','allow','',1,'')`); err != nil {
		t.Fatal(err)
	}
	if err := deliver("sender@example.test"); err != nil {
		t.Fatalf("allowed sender was scanned: %v", err)
	}

	if _, err := a.db.Exec(`INSERT INTO inbound_rules(pattern_type,pattern,action,note,created_at,created_by)
		VALUES('address','blocked@example.test','block','',1,'')`); err != nil {
		t.Fatal(err)
	}
	err := deliver("blocked@example.test")
	if err == nil || !strings.Contains(err.Error(), "550") {
		t.Fatalf("blocked sender was accepted: %v", err)
	}

	var folders []string
	rows, err := a.db.Query(`SELECT folder FROM letters WHERE owner=? ORDER BY id`, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var folder string
		if err := rows.Scan(&folder); err != nil {
			t.Fatal(err)
		}
		folders = append(folders, folder)
	}
	if len(folders) != 2 || folders[0] != "junk" || folders[1] != "inbox" {
		t.Fatalf("unexpected stored mail: %v", folders)
	}
}

func TestInboundRuleFallbackOnPeerIP(t *testing.T) {
	a := alertTestApp(t)
	if _, err := a.db.Exec(`INSERT INTO inbound_rules(pattern_type,pattern,action,note,created_at,created_by)
		VALUES('ip','203.0.113.77','block','',1,'')`); err != nil {
		t.Fatal(err)
	}
	decision, err := a.inboundRuleDecision(context.Background(), "someone@example.test", "203.0.113.77")
	if err != nil {
		t.Fatal(err)
	}
	if decision != inboundRuleBlock {
		t.Fatalf("IP rule did not match: %q", decision)
	}
}
