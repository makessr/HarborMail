package server

import (
	"context"
	"testing"
	"time"
)

func TestPurgeQuarantineKeepsRecentMail(t *testing.T) {
	a := alertTestApp(t)
	now := time.Now().Unix()
	for _, stamp := range []int64{now - 40*86400, now - 5*86400} {
		if _, err := a.db.Exec(`INSERT INTO inbound_quarantine(sender,recipients,stamp,mail_size,raw)
			VALUES('spam@example.test','[]',?,128,'')`, stamp); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := a.purgeQuarantine(context.Background(), 30)
	if err != nil || deleted != 1 {
		t.Fatalf("purge deleted %d rows (err %v)", deleted, err)
	}
	var remaining int
	if err := a.db.QueryRow(`SELECT COUNT(1) FROM inbound_quarantine`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("expected one message to survive, got %d", remaining)
	}
}

func TestPurgeQuarantineDisabled(t *testing.T) {
	a := alertTestApp(t)
	if _, err := a.db.Exec(`INSERT INTO inbound_quarantine(sender,recipients,stamp,mail_size,raw)
		VALUES('spam@example.test','[]',1,128,'')`); err != nil {
		t.Fatal(err)
	}
	deleted, err := a.purgeQuarantine(context.Background(), 0)
	if err != nil || deleted != 0 {
		t.Fatalf("disabled retention deleted %d rows (err %v)", deleted, err)
	}
}
