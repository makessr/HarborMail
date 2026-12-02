package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBackupReportReadsStatusFile(t *testing.T) {
	a := alertTestApp(t)
	status := filepath.Join(t.TempDir(), "harbor-backup.prom")
	recent := time.Now().Add(-2 * time.Hour).Unix()
	if err := os.WriteFile(status, []byte(fmt.Sprintf("harbor_backup_last_success_timestamp_seconds %d\n", recent)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARBOR_BACKUP_STATUS_FILE", status)

	report := a.backupReport()
	if !report.Configured || report.LastSuccess != recent || report.Stale {
		t.Fatalf("unexpected report: %+v", report)
	}
	recorder := httptest.NewRecorder()
	a.adminBackups(recorder, httptest.NewRequest(http.MethodGet, "/api/admin/backups", nil), "admin@harbor.test")
	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), `"configured":true`) {
		t.Fatalf("handler failed: %d %s", recorder.Code, recorder.Body)
	}
}

func TestBackupReportFlagsStaleStatus(t *testing.T) {
	a := alertTestApp(t)
	status := filepath.Join(t.TempDir(), "harbor-backup.prom")
	old := time.Now().Add(-48 * time.Hour).Unix()
	if err := os.WriteFile(status, []byte(fmt.Sprintf("harbor_backup_last_success_timestamp_seconds %d\n", old)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HARBOR_BACKUP_STATUS_FILE", status)
	if report := a.backupReport(); !report.Stale {
		t.Fatalf("stale backup was not flagged: %+v", report)
	}
}

func TestBackupReportListsLocalDirectory(t *testing.T) {
	a := alertTestApp(t)
	directory := t.TempDir()
	files := map[string]string{
		"compose-20261201T200000Z": "snapshot",
		"harbor.sql.gz":            "dump",
		".hidden":                  "skip",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HARBOR_BACKUP_DIR", directory)
	report := a.backupReport()
	if len(report.Entries) != 2 {
		t.Fatalf("unexpected entries: %+v", report.Entries)
	}
	if report.TotalBytes != int64(len("snapshot")+len("dump")) {
		t.Fatalf("unexpected total: %d", report.TotalBytes)
	}
	for _, entry := range report.Entries {
		if entry.Kind == "archive" && entry.Name != "harbor.sql.gz" {
			t.Fatalf("archive kind assigned to %q", entry.Name)
		}
	}

	t.Setenv("HARBOR_BACKUP_DIR", "relative/dir")
	if report := a.backupReport(); !strings.Contains(report.Note, "绝对路径") {
		t.Fatalf("relative directory was accepted: %q", report.Note)
	}
}
