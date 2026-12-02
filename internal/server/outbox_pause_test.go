package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOutboxPauseBlocksClaims(t *testing.T) {
	a := alertTestApp(t)
	// A configured relay keeps the claim query independent of local targets.
	a.relay = domainRelay{Address: "relay.example.test"}
	seedQueuedMail(t, a, 1, time.Now().Add(-time.Minute).Unix())
	store := outboxStorePaused{outboxStore{a}}

	a.outboxPaused.Store(true)
	job, err := store.Claim()
	if err != nil || job != nil {
		t.Fatalf("paused store claimed work: job=%v err=%v", job, err)
	}

	a.outboxPaused.Store(false)
	job, err = store.Claim()
	if err != nil || job == nil {
		t.Fatalf("resumed store did not claim work: job=%v err=%v", job, err)
	}
}

func TestOutboxPauseHonoursStartupFlag(t *testing.T) {
	a := alertTestApp(t)
	if a.outboxIsPaused() {
		t.Fatal("fresh app must not be paused")
	}
	a.outboxPaused.Store(true)
	if !a.outboxIsPaused() {
		t.Fatal("runtime pause was ignored")
	}
	a.outboxPaused.Store(false)
	a.pauseOutbox = true
	if !a.outboxIsPaused() {
		t.Fatal("startup flag was ignored")
	}
}

func TestAdminOutboxPauseHandler(t *testing.T) {
	a := alertTestApp(t)
	body := strings.NewReader(`{"paused":true}`)
	recorder := httptest.NewRecorder()
	a.adminSetOutboxPause(recorder, httptest.NewRequest(http.MethodPost, "/api/admin/outbox-pause", body), "admin@harbor.test")
	if recorder.Code != http.StatusOK || !a.outboxPaused.Load() {
		t.Fatalf("pause failed: %d %s", recorder.Code, recorder.Body)
	}
	var payload map[string]bool
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil || !payload["paused"] {
		t.Fatalf("unexpected response: %s", recorder.Body)
	}

	recorder = httptest.NewRecorder()
	a.adminOutboxPause(recorder, httptest.NewRequest(http.MethodGet, "/api/admin/outbox-pause", nil), "admin@harbor.test")
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"paused":true`) {
		t.Fatalf("status read failed: %d %s", recorder.Code, recorder.Body)
	}

	a.pauseOutbox = true
	recorder = httptest.NewRecorder()
	a.adminSetOutboxPause(recorder, httptest.NewRequest(http.MethodPost, "/api/admin/outbox-pause",
		strings.NewReader(`{"paused":false}`)), "admin@harbor.test")
	if recorder.Code != http.StatusConflict {
		t.Fatalf("expected conflict while the startup flag is set, got %d", recorder.Code)
	}
}
