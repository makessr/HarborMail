package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// groupTestApp prepares an app with two managed accounts and one registered domain.
func groupTestApp(t *testing.T) *app {
	t.Helper()
	a := alertTestApp(t)
	ctx := context.Background()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO managed_domains(name) VALUES('harbor.test')`); err != nil {
		t.Fatal(err)
	}
	a.accounts = map[string][]byte{
		"admin@harbor.test":      []byte("hash-admin"),
		"operations@harbor.test": []byte("hash-operations"),
	}
	return a
}

func adminJSON(t *testing.T, a *app, method, target, body string, params map[string]string,
	handler func(http.ResponseWriter, *http.Request, string)) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range params {
		request.SetPathValue(key, value)
	}
	recorder := httptest.NewRecorder()
	handler(recorder, request, "admin@harbor.test")
	return recorder
}

func TestDestinationsExpandsGroup(t *testing.T) {
	a := groupTestApp(t)
	ctx := context.Background()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO mail_groups(address, created_at) VALUES('team@harbor.test', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO mail_group_members(address, member) VALUES
		('team@harbor.test','operations@harbor.test'),('team@harbor.test','admin@harbor.test')`); err != nil {
		t.Fatal(err)
	}

	targets, err := a.destinations(ctx, a.db, "team@harbor.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 2 {
		t.Fatalf("expected two expanded destinations, got %+v", targets)
	}
	for _, target := range targets {
		if target.owner == "" || target.address != target.owner {
			t.Fatalf("unexpected member destination: %+v", target)
		}
	}
}

func TestDestinationsFallsBackToCatchAll(t *testing.T) {
	a := groupTestApp(t)
	ctx := context.Background()
	if _, err := a.db.ExecContext(ctx, `UPDATE managed_domains SET catch_all='operations@harbor.test' WHERE name='harbor.test'`); err != nil {
		t.Fatal(err)
	}

	targets, err := a.destinations(ctx, a.db, "someone@harbor.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].owner != "operations@harbor.test" || targets[0].address != "someone@harbor.test" {
		t.Fatalf("unexpected catch-all destination: %+v", targets)
	}

	targets, err = a.destinations(ctx, a.db, "someone@elsewhere.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].owner != "" {
		t.Fatalf("unknown domain must stay unresolved: %+v", targets)
	}
}

func TestAdminChangeMailGroupValidatesMembers(t *testing.T) {
	a := groupTestApp(t)
	recorder := adminJSON(t, a, "POST", "/api/admin/mail-groups",
		`{"address":"team@harbor.test","members":["admin@harbor.test","admin@harbor.test","ghost@harbor.test"]}`,
		nil, a.adminChangeMailGroup)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for an unknown member, got %d %s", recorder.Code, recorder.Body)
	}
}

func TestAdminMailGroupLifecycle(t *testing.T) {
	a := groupTestApp(t)
	recorder := adminJSON(t, a, "POST", "/api/admin/mail-groups",
		`{"address":"team@harbor.test","members":["admin@harbor.test","operations@harbor.test"]}`,
		nil, a.adminChangeMailGroup)
	if recorder.Code != http.StatusOK {
		t.Fatalf("create failed: %d %s", recorder.Code, recorder.Body)
	}
	var created mailGroup
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil || len(created.Members) != 2 {
		t.Fatalf("unexpected create response: %s", recorder.Body)
	}

	recorder = adminJSON(t, a, "GET", "/api/admin/mail-groups", "",
		nil, a.adminMailGroups)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "team@harbor.test") {
		t.Fatalf("list failed: %d %s", recorder.Code, recorder.Body)
	}

	recorder = adminJSON(t, a, "DELETE", "/api/admin/mail-groups/team@harbor.test", "",
		map[string]string{"address": "team@harbor.test"}, a.adminDeleteMailGroup)
	if recorder.Code != http.StatusOK {
		t.Fatalf("delete failed: %d %s", recorder.Code, recorder.Body)
	}
	members, err := mailGroupMembers(context.Background(), a.db, "team@harbor.test")
	if err != nil || len(members) != 0 {
		t.Fatalf("members left behind: %v err %v", members, err)
	}
}

func TestAdminDomainCatchAllRequiresAccount(t *testing.T) {
	a := groupTestApp(t)
	recorder := adminJSON(t, a, "PUT", "/api/admin/domains/harbor.test/catch-all",
		`{"catchAll":"ghost@harbor.test"}`, map[string]string{"domain": "harbor.test"}, a.adminDomainCatchAll)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for an unknown mailbox, got %d %s", recorder.Code, recorder.Body)
	}

	recorder = adminJSON(t, a, "PUT", "/api/admin/domains/harbor.test/catch-all",
		`{"catchAll":"operations@harbor.test"}`, map[string]string{"domain": "harbor.test"}, a.adminDomainCatchAll)
	if recorder.Code != http.StatusOK {
		t.Fatalf("update failed: %d %s", recorder.Code, recorder.Body)
	}
	owner, err := domainCatchAll(context.Background(), a.db, "harbor.test")
	if err != nil || owner != "operations@harbor.test" {
		t.Fatalf("unexpected catch-all %q err %v", owner, err)
	}
}

func TestGroupTablesExist(t *testing.T) {
	a := groupTestApp(t)
	for _, table := range []string{"mail_groups", "mail_group_members"} {
		var count int
		if err := a.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("missing table %s", table)
		}
	}
	var catchAll string
	if err := a.db.QueryRow(`SELECT catch_all FROM managed_domains LIMIT 1`).Scan(&catchAll); err != nil {
		t.Fatalf("catch_all column missing: %v", err)
	}
}
func inboxCount(t *testing.T, a *app, owner string) int {
	t.Helper()
	var count int
	if err := a.db.QueryRow(`SELECT COUNT(1) FROM letters WHERE owner=? AND folder='inbox'`, owner).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestGroupDeliveryReachesEveryMember(t *testing.T) {
	a := groupTestApp(t)
	ctx := context.Background()
	if _, err := a.db.ExecContext(ctx, `INSERT INTO mail_groups(address, created_at) VALUES('team@harbor.test', 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO mail_group_members(address, member) VALUES
		('team@harbor.test','operations@harbor.test'),('team@harbor.test','admin@harbor.test')`); err != nil {
		t.Fatal(err)
	}
	targets, err := a.destinations(ctx, a.db, "team@harbor.test")
	if err != nil {
		t.Fatal(err)
	}
	session := &delivery{app: a, sender: "sender@example.test", recipients: targets}
	if err := session.Data(strings.NewReader("Subject: group probe\r\n\r\nBody\r\n")); err != nil {
		t.Fatalf("group delivery failed: %v", err)
	}
	for _, owner := range []string{"admin@harbor.test", "operations@harbor.test"} {
		if got := inboxCount(t, a, owner); got != 1 {
			t.Fatalf("%s received %d copies", owner, got)
		}
	}
}

func TestCatchAllDeliveryReachesFallback(t *testing.T) {
	a := groupTestApp(t)
	ctx := context.Background()
	if _, err := a.db.ExecContext(ctx, `UPDATE managed_domains SET catch_all='operations@harbor.test' WHERE name='harbor.test'`); err != nil {
		t.Fatal(err)
	}
	targets, err := a.destinations(ctx, a.db, "sales@harbor.test")
	if err != nil {
		t.Fatal(err)
	}
	session := &delivery{app: a, sender: "sender@example.test", recipients: targets}
	if err := session.Data(strings.NewReader("Subject: catch all probe\r\n\r\nBody\r\n")); err != nil {
		t.Fatalf("catch-all delivery failed: %v", err)
	}
	if got := inboxCount(t, a, "operations@harbor.test"); got != 1 {
		t.Fatalf("fallback mailbox received %d copies", got)
	}
	if got := inboxCount(t, a, "admin@harbor.test"); got != 0 {
		t.Fatalf("unrelated mailbox received %d copies", got)
	}
}