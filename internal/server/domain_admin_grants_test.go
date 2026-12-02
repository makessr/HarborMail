package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestDomainAdminGrantLifecycle(t *testing.T) {
	a := groupTestApp(t)
	ctx := context.Background()

	recorder := adminJSON(t, a, http.MethodPost, "/api/admin/domain-admins",
		`{"address":"operations@harbor.test","domain":"harbor.test"}`, nil, a.adminGrantDomainAdmin)
	if recorder.Code != http.StatusOK {
		t.Fatalf("grant failed: %d %s", recorder.Code, recorder.Body)
	}
	if scope := a.domainScopes(ctx, "operations@harbor.test"); !scope["harbor.test"] {
		t.Fatalf("grant did not extend the scope: %v", scope)
	}
	if !a.canManageDomain(ctx, "operations@harbor.test", "harbor.test") {
		t.Fatal("domain administrator cannot manage the granted domain")
	}

	recorder = adminJSON(t, a, http.MethodGet, "/api/admin/domain-admins", "", nil, a.adminDomainAdmins)
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"source":"ui"`) {
		t.Fatalf("grant listing failed: %d %s", recorder.Code, recorder.Body)
	}

	recorder = adminJSON(t, a, http.MethodDelete, "/api/admin/domain-admins/operations@harbor.test/harbor.test", "",
		map[string]string{"address": "operations@harbor.test", "domain": "harbor.test"}, a.adminRevokeDomainAdmin)
	if recorder.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", recorder.Code, recorder.Body)
	}
	if scope := a.domainScopes(ctx, "operations@harbor.test"); len(scope) != 0 {
		t.Fatalf("revoke left scope behind: %v", scope)
	}

	recorder = adminJSON(t, a, http.MethodDelete, "/api/admin/domain-admins/operations@harbor.test/harbor.test", "",
		map[string]string{"address": "operations@harbor.test", "domain": "harbor.test"}, a.adminRevokeDomainAdmin)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for a missing grant, got %d", recorder.Code)
	}
}

func TestDomainAdminGrantValidation(t *testing.T) {
	a := groupTestApp(t)
	cases := map[string]struct {
		body string
		code int
	}{
		"unknown account":      {`{"address":"ghost@harbor.test","domain":"harbor.test"}`, http.StatusBadRequest},
		"unregistered domain":  {`{"address":"operations@harbor.test","domain":"elsewhere.test"}`, http.StatusBadRequest},
		"global administrator": {`{"address":"admin@harbor.test","domain":"harbor.test"}`, http.StatusBadRequest},
	}
	for name, tc := range cases {
		recorder := adminJSON(t, a, http.MethodPost, "/api/admin/domain-admins", tc.body, nil, a.adminGrantDomainAdmin)
		if recorder.Code != tc.code {
			t.Fatalf("%s: got %d, want %d (%s)", name, recorder.Code, tc.code, recorder.Body)
		}
	}
}

func TestDomainAdminConfigGrantStays(t *testing.T) {
	a := groupTestApp(t)
	a.domainAdmins = map[string]map[string]bool{"operations@harbor.test": {"harbor.test": true}}
	recorder := adminJSON(t, a, http.MethodDelete, "/api/admin/domain-admins/operations@harbor.test/harbor.test", "",
		map[string]string{"address": "operations@harbor.test", "domain": "harbor.test"}, a.adminRevokeDomainAdmin)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("expected conflict for a configured grant, got %d (%s)", recorder.Code, recorder.Body)
	}
	if scope := a.domainScopes(context.Background(), "operations@harbor.test"); !scope["harbor.test"] {
		t.Fatal("configured grant disappeared")
	}
}
