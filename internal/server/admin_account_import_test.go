package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func importTestApp(t *testing.T) (*app, string) {
	t.Helper()
	a := alertTestApp(t)
	hash, err := hashPrimaryPassword(nil, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	a.accounts = map[string][]byte{"admin@harbor.test": hash}
	if _, err := a.db.Exec(`INSERT INTO managed_domains(name, catch_all) VALUES('harbor.test','')`); err != nil {
		t.Fatal(err)
	}
	return a, "correct horse battery staple"
}

func importRequest(body string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, "/api/admin/accounts/import", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	return request
}

func TestParseAccountCSV(t *testing.T) {
	rows, err := parseAccountCSV("# comment\nemail,password,quota_mib\none@harbor.test,long-enough-password,0\ntwo@harbor.test,long-enough-password,512\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Email != "one@harbor.test" || rows[1].Quota != 512 {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	for _, bad := range []string{
		"not-an-address,long-enough-password",
		"a@harbor.test,short",
		"a@harbor.test,long-enough-password,abc",
	} {
		if _, err := parseAccountCSV(bad); err == nil {
			t.Fatalf("expected an error for %q", bad)
		}
	}
}

func TestAdminImportAccountsCreatesMailboxes(t *testing.T) {
	a, password := importTestApp(t)
	body, _ := json.Marshal(map[string]string{
		"password": password,
		"csv":      "email,password\nnew1@harbor.test,long-enough-password\nnew2@harbor.test,long-enough-password\n",
	})
	recorder := httptest.NewRecorder()
	a.adminImportAccounts(recorder, importRequest(string(body)), "admin@harbor.test")
	if recorder.Code != http.StatusCreated {
		t.Fatalf("import failed: %d %s", recorder.Code, recorder.Body)
	}
	var result accountImportResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Created != 2 {
		t.Fatalf("created %d mailboxes", result.Created)
	}
	for _, email := range []string{"new1@harbor.test", "new2@harbor.test"} {
		var hash string
		if err := a.db.QueryRow(`SELECT password_hash FROM managed_accounts WHERE email=?`, email).Scan(&hash); err != nil {
			t.Fatalf("%s missing: %v", email, err)
		}
		if _, err := a.authenticate(email, "long-enough-password"); err != nil {
			t.Fatalf("%s cannot log in: %v", email, err)
		}
	}
}

func TestAdminImportSkipsExistingAccounts(t *testing.T) {
	a, password := importTestApp(t)
	body, _ := json.Marshal(map[string]string{
		"password": password,
		"csv":      "admin@harbor.test,long-enough-password\nfresh@harbor.test,long-enough-password\n",
	})
	recorder := httptest.NewRecorder()
	a.adminImportAccounts(recorder, importRequest(string(body)), "admin@harbor.test")
	if recorder.Code != http.StatusCreated {
		t.Fatalf("import failed: %d %s", recorder.Code, recorder.Body)
	}
	var result accountImportResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Created != 1 || len(result.Skipped) != 1 || result.Skipped[0] != "admin@harbor.test" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestAdminImportRejectsWrongPassword(t *testing.T) {
	a, _ := importTestApp(t)
	body, _ := json.Marshal(map[string]string{"password": "wrong-password-value", "csv": "x@harbor.test,long-enough-password"})
	recorder := httptest.NewRecorder()
	a.adminImportAccounts(recorder, importRequest(string(body)), "admin@harbor.test")
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", recorder.Code)
	}
	var count int
	if err := a.db.QueryRow(`SELECT COUNT(1) FROM managed_accounts`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("mailboxes were created without a valid password")
	}
}

func TestAdminExportAccounts(t *testing.T) {
	a, _ := importTestApp(t)
	if _, err := a.db.Exec(`INSERT INTO managed_accounts(email,password_hash) VALUES('listed@harbor.test','x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO mailbox_quota(owner,used_bytes,limit_mib) VALUES('listed@harbor.test',0,256)`); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	a.adminExportAccounts(recorder, httptest.NewRequest(http.MethodGet, "/api/admin/accounts/export", nil), "admin@harbor.test")
	if recorder.Code != http.StatusOK {
		t.Fatalf("export failed: %d", recorder.Code)
	}
	if ct := recorder.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("unexpected content type %q", ct)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "listed@harbor.test,256") || strings.Contains(body, "password") {
		t.Fatalf("unexpected export:\n%s", body)
	}
}
