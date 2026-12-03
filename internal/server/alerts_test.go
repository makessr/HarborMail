package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func alertTestApp(t *testing.T) *app {
	t.Helper()
	db, err := openDB("sqlite", filepath.Join(t.TempDir(), "mail.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &app{
		db: db, dbDriver: "sqlite", domain: "harbor.test",
		accounts: map[string][]byte{"admin@harbor.test": []byte("admin-hash")},
		admins:   map[string]bool{"admin@harbor.test": true},
	}
}

func seedQueuedMail(t *testing.T, a *app, count int, due int64) {
	t.Helper()
	for i := 0; i < count; i++ {
		if _, err := a.db.Exec(`INSERT INTO outbox
			(sender,recipient,subject,body,stamp,raw,state,due) VALUES(?,?,?,?,?,?,?,?)`,
			"owner@harbor.test", "friend@example.test", "queued", "body", time.Now().Unix(),
			[]byte("Subject: queued\r\n\r\nbody\r\n"), "queued", due); err != nil {
			t.Fatal(err)
		}
	}
}

func countAdminMail(t *testing.T, a *app) int {
	t.Helper()
	var count int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM letters WHERE owner='admin@harbor.test' AND folder='inbox'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestQueueAlertFiresAndDeliversOnce(t *testing.T) {
	a := alertTestApp(t)
	ctx := context.Background()
	seedQueuedMail(t, a, alertQueueDepth+1, time.Now().Add(-10*time.Minute).Unix())

	conditions, err := a.alertConditions(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 1 || conditions[0].kind != alertKindQueue {
		t.Fatalf("expected a queue alert, got %+v", conditions)
	}
	a.evaluateAlerts(ctx, false)

	if count := countAdminMail(t, a); count != 1 {
		t.Fatalf("expected one alert mail, got %d", count)
	}
	var subject string
	if err := a.db.QueryRow(`SELECT subject FROM letters WHERE owner='admin@harbor.test'`).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(subject, "投递队列积压") {
		t.Fatalf("unexpected alert subject %q", subject)
	}

	// A second evaluation inside the repeat window refreshes the row but must
	// not send another message.
	a.evaluateAlerts(ctx, false)
	if count := countAdminMail(t, a); count != 1 {
		t.Fatalf("alert repeated inside the quiet window: %d mails", count)
	}
	var lastSent int64
	if err := a.db.QueryRow(`SELECT last_sent FROM admin_alerts`).Scan(&lastSent); err != nil {
		t.Fatal(err)
	}
	if lastSent == 0 {
		t.Fatal("last_sent was not recorded")
	}
}

func TestQueueAlertClearsWhenQueueEmpties(t *testing.T) {
	a := alertTestApp(t)
	ctx := context.Background()
	seedQueuedMail(t, a, alertQueueDepth+1, time.Now().Add(-10*time.Minute).Unix())
	a.evaluateAlerts(ctx, false)

	if _, err := a.db.Exec(`DELETE FROM outbox`); err != nil {
		t.Fatal(err)
	}
	a.evaluateAlerts(ctx, false)
	var count int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM admin_alerts`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("resolved alert kept %d rows", count)
	}
}

func TestQueueAlertIgnoresShortQueueAndRecentDue(t *testing.T) {
	a := alertTestApp(t)
	ctx := context.Background()
	seedQueuedMail(t, a, 3, time.Now().Unix())
	conditions, err := a.alertConditions(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 0 {
		t.Fatalf("unexpected alerts for a short fresh queue: %+v", conditions)
	}

	// A paused outbox holds mail on purpose; the alert must stay quiet.
	seedQueuedMail(t, a, alertQueueDepth+1, time.Now().Add(-time.Hour).Unix())
	a.pauseOutbox = true
	conditions, err = a.alertConditions(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 0 {
		t.Fatalf("unexpected alerts while the outbox is paused: %+v", conditions)
	}
}

func TestStorageAlertUsesThreshold(t *testing.T) {
	a := alertTestApp(t)
	ctx := context.Background()
	if _, err := a.db.Exec(`INSERT INTO mailbox_storage_alerts(owner,threshold_mib) VALUES(?,?)`, "big@harbor.test", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := a.db.Exec(`INSERT INTO letters(owner,sender,recipient,subject,body,stamp,folder,origin,raw)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		"big@harbor.test", "a@example.test", "big@harbor.test", "large", "body",
		time.Now().Unix(), "inbox", "inbox", make([]byte, 2<<20)); err != nil {
		t.Fatal(err)
	}
	conditions, err := a.storageAlerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 1 || conditions[0].kind != alertKindStorage || conditions[0].subject != "big@harbor.test" {
		t.Fatalf("expected a storage alert, got %+v", conditions)
	}
}

func TestBackupAlertUsesStatusFile(t *testing.T) {
	status := filepath.Join(t.TempDir(), "backup-status")
	t.Setenv("HARBOR_BACKUP_STATUS_FILE", status)
	a := alertTestApp(t)

	alert, err := a.backupAlert()
	if err != nil {
		t.Fatal(err)
	}
	if alert == nil || alert.kind != alertKindBackup {
		t.Fatalf("missing status file should alert, got %+v", alert)
	}

	if err := os.WriteFile(status, []byte("verified 2026-12-02\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	alert, err = a.backupAlert()
	if err != nil {
		t.Fatal(err)
	}
	if alert != nil {
		t.Fatalf("fresh status file should not alert, got %+v", alert)
	}

	old := time.Now().Add(-2 * alertBackupStale)
	if err := os.Chtimes(status, old, old); err != nil {
		t.Fatal(err)
	}
	alert, err = a.backupAlert()
	if err != nil {
		t.Fatal(err)
	}
	if alert == nil {
		t.Fatal("stale status file should alert")
	}
}

func TestScannerAlertUsesRecordedFailure(t *testing.T) {
	t.Setenv("HARBOR_ALERTS", "on")
	scanHealth.mu.Lock()
	scanHealth.lastError = time.Time{}
	scanHealth.detail = ""
	scanHealth.mu.Unlock()
	t.Cleanup(func() {
		scanHealth.mu.Lock()
		scanHealth.lastError = time.Time{}
		scanHealth.detail = ""
		scanHealth.mu.Unlock()
	})
	a := alertTestApp(t)
	conditions, err := a.alertConditions(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 0 {
		t.Fatalf("unexpected scanner alert without failures: %+v", conditions)
	}

	recordScanFailure("dial tcp 10.0.0.2:11333: connect: connection refused")
	conditions, err = a.alertConditions(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 1 || conditions[0].kind != alertKindScanner {
		t.Fatalf("expected a scanner alert, got %+v", conditions)
	}
	if !strings.Contains(conditions[0].detail, "connection refused") {
		t.Fatalf("scanner detail lost the failure: %q", conditions[0].detail)
	}
}

func countMailTo(t *testing.T, a *app, owner string) int {
	t.Helper()
	var count int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM letters WHERE owner=? AND folder='inbox'`, owner).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAdminAlertFallsBackToPostmaster(t *testing.T) {
	t.Setenv("HARBOR_ALERTS", "on")
	a := alertTestApp(t)
	a.admins = map[string]bool{}
	a.accounts = map[string][]byte{"postmaster@harbor.test": []byte("postmaster-hash")}
	ctx := context.Background()
	seedQueuedMail(t, a, alertQueueDepth+1, time.Now().Add(-10*time.Minute).Unix())

	a.evaluateAlerts(ctx, false)

	if count := countMailTo(t, a, "postmaster@harbor.test"); count != 1 {
		t.Fatalf("expected the alert to reach postmaster, got %d", count)
	}
	if count := countMailTo(t, a, "admin@harbor.test"); count != 0 {
		t.Fatalf("unexpected alert for the removed administrator, got %d", count)
	}
	var body string
	if err := a.db.QueryRow(`SELECT body FROM letters WHERE owner='postmaster@harbor.test'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "HARBOR_ALERTS=off") {
		t.Fatalf("alert body missing the opt-out hint: %q", body)
	}
}

func TestAdminAlertSkipsWithoutAnyMailbox(t *testing.T) {
	t.Setenv("HARBOR_ALERTS", "on")
	a := alertTestApp(t)
	a.admins = map[string]bool{}
	a.accounts = map[string][]byte{"owner@harbor.test": []byte("owner-hash")}
	ctx := context.Background()
	seedQueuedMail(t, a, alertQueueDepth+1, time.Now().Add(-10*time.Minute).Unix())

	a.evaluateAlerts(ctx, false)

	var count int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM letters WHERE folder='inbox'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("alert without any recipient should be skipped, got %d mails", count)
	}
	if count := countAdminMail(t, a); count != 0 {
		t.Fatalf("unexpected administrator mail, got %d", count)
	}
}

func TestPostmasterMailboxRequiresARealAccount(t *testing.T) {
	a := alertTestApp(t)
	a.admins = map[string]bool{}
	ctx := context.Background()
	if got := a.postmasterMailbox(ctx); got != "" {
		t.Fatalf("postmaster without an account should not be used, got %q", got)
	}
	if _, err := a.db.Exec(`INSERT INTO managed_accounts(email,password_hash) VALUES(?,?)`,
		"postmaster@harbor.test", []byte("hash")); err != nil {
		t.Fatal(err)
	}
	if got := a.postmasterMailbox(ctx); got != "postmaster@harbor.test" {
		t.Fatalf("expected the managed postmaster mailbox, got %q", got)
	}
	if _, err := a.db.Exec(`INSERT INTO mailbox_retirements(owner,retired_at,previous_suspended) VALUES(?,?,?)`,
		"postmaster@harbor.test", time.Now().Unix(), false); err != nil {
		t.Fatal(err)
	}
	if got := a.postmasterMailbox(ctx); got != "" {
		t.Fatalf("retired postmaster should not receive alerts, got %q", got)
	}
}
