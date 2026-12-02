package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLogBufferKeepsRecentLines(t *testing.T) {
	buffer := newLogBuffer()
	buffer.limit = 3
	buffer.Write([]byte("first line\nsecond line\n"))
	buffer.Write([]byte("third line\nfourth line\n"))
	entries := buffer.since(0, logLevelAll)
	if len(entries) != 3 || entries[0].Line != "second line" || entries[2].Line != "fourth line" {
		t.Fatalf("unexpected buffer contents: %+v", entries)
	}
	if entries[2].Seq <= entries[0].Seq {
		t.Fatalf("sequence numbers are not increasing: %+v", entries)
	}
}

func TestLogBufferFiltersErrors(t *testing.T) {
	buffer := newLogBuffer()
	buffer.Write([]byte("inbound scanner unavailable\nSMTP relay failed: timeout\n"))
	entries := buffer.since(0, logLevelError)
	if len(entries) != 1 || entries[0].Level != logLevelError || !strings.Contains(entries[0].Line, "relay failed") {
		t.Fatalf("unexpected filtered entries: %+v", entries)
	}
	if all := buffer.since(0, logLevelAll); len(all) != 2 {
		t.Fatalf("expected both lines without the filter, got %d", len(all))
	}
}

func TestAdminLogsEndpoint(t *testing.T) {
	a := alertTestApp(t)
	a.logs = newLogBuffer()
	a.logs.Write([]byte("queue worker started\nrelay failed: connection refused\n"))
	recorder := httptest.NewRecorder()
	a.adminLogs(recorder, httptest.NewRequest(http.MethodGet, "/api/admin/logs?level=error", nil), "admin@harbor.test")
	if recorder.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", recorder.Code)
	}
	var payload struct {
		Entries []logEntry `json:"entries"`
		Level   string     `json:"level"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Entries) != 1 || payload.Level != logLevelError {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	recorder = httptest.NewRecorder()
	a.adminLogs(recorder, httptest.NewRequest(http.MethodGet, "/api/admin/logs?after=1", nil), "admin@harbor.test")
	if !strings.Contains(recorder.Body.String(), "relay failed") || strings.Contains(recorder.Body.String(), "worker started") {
		t.Fatalf("after filter did not work: %s", recorder.Body)
	}
}
