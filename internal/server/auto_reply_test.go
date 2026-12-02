package server

import (
	"context"
	"strings"
	"testing"
	"time"
)

const autoReplyOwner = "owner@harbor.test"

func autoReplyTestApp(t *testing.T) *app {
	t.Helper()
	a := alertTestApp(t)
	a.accounts = map[string][]byte{autoReplyOwner: nil, "boss@harbor.test": nil}
	return a
}

func enableAutoReply(t *testing.T, a *app, settings autoReplySettings) {
	t.Helper()
	settings.Enabled = true
	if err := a.saveAutoReply(context.Background(), autoReplyOwner, settings); err != nil {
		t.Fatalf("save auto reply: %v", err)
	}
}

func deliverToOwner(t *testing.T, a *app, sender, raw string) {
	t.Helper()
	session := &delivery{app: a, sender: sender,
		recipients: []mailDestination{{address: autoReplyOwner, owner: autoReplyOwner}}}
	if err := session.Data(strings.NewReader(raw)); err != nil {
		t.Fatalf("delivery from %s failed: %v", sender, err)
	}
}

func autoReplyRows(t *testing.T, a *app) []string {
	t.Helper()
	rows, err := a.db.Query(`SELECT recipient FROM outbox ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var recipients []string
	for rows.Next() {
		var recipient string
		if err := rows.Scan(&recipient); err != nil {
			t.Fatal(err)
		}
		recipients = append(recipients, recipient)
	}
	return recipients
}

func TestAutoReplyAnswersOncePerSender(t *testing.T) {
	a := autoReplyTestApp(t)
	enableAutoReply(t, a, autoReplySettings{Subject: "请假", Body: "周五回来"})

	deliverToOwner(t, a, "friend@example.test", "Subject: 周末安排\r\n\r\n你好")
	deliverToOwner(t, a, "friend@example.test", "Subject: 再问一次\r\n\r\n在吗")

	recipients := autoReplyRows(t, a)
	if len(recipients) != 1 || recipients[0] != "friend@example.test" {
		t.Fatalf("expected one reply to the sender, got %v", recipients)
	}
	var subject, raw string
	if err := a.db.QueryRow(`SELECT subject, raw FROM outbox WHERE recipient='friend@example.test'`).
		Scan(&subject, &raw); err != nil {
		t.Fatal(err)
	}
	if subject != "请假: 周末安排" {
		t.Fatalf("unexpected subject %q", subject)
	}
	if !strings.Contains(raw, "\r\nAuto-Submitted: auto-replied\r\n") {
		t.Fatalf("reply is missing the Auto-Submitted header:\n%s", raw)
	}
}

func TestAutoReplyHonoursWindowAndGuard(t *testing.T) {
	a := autoReplyTestApp(t)
	now := time.Now()
	enableAutoReply(t, a, autoReplySettings{StartAt: now.Add(time.Hour).Unix()})

	deliverToOwner(t, a, "friend@example.test", "Subject: 早到了\r\n\r\n你好")
	if rows := autoReplyRows(t, a); len(rows) != 0 {
		t.Fatalf("reply sent before the window opened: %v", rows)
	}

	enableAutoReply(t, a, autoReplySettings{EndAt: now.Add(-time.Minute).Unix()})
	deliverToOwner(t, a, "friend@example.test", "Subject: 过期了\r\n\r\n你好")
	if rows := autoReplyRows(t, a); len(rows) != 0 {
		t.Fatalf("reply sent after the window closed: %v", rows)
	}

	enableAutoReply(t, a, autoReplySettings{})
	deliverToOwner(t, a, "friend@example.test",
		"Subject: 列表邮件\r\nList-Id: <list.example.test>\r\n\r\n你好")
	deliverToOwner(t, a, "friend@example.test",
		"Subject: 自动回复\r\nAuto-Submitted: auto-replied\r\n\r\n你好")
	if rows := autoReplyRows(t, a); len(rows) != 0 {
		t.Fatalf("guarded message was answered: %v", rows)
	}
}

func TestAutoReplySkipsJunkAndOwnAddress(t *testing.T) {
	a := autoReplyTestApp(t)
	a.spamScanner = inboundRuleScanner(t)
	enableAutoReply(t, a, autoReplySettings{})
	// The scanner rejects every message, so it lands in junk.
	deliverToOwner(t, a, "friend@example.test", "Subject: 垃圾\r\n\r\n你好")
	if rows := autoReplyRows(t, a); len(rows) != 0 {
		t.Fatalf("junk message was answered: %v", rows)
	}

	a.spamScanner = nil
	deliverToOwner(t, a, autoReplyOwner, "Subject: 自己发的\r\n\r\n你好")
	if rows := autoReplyRows(t, a); len(rows) != 0 {
		t.Fatalf("self-addressed message was answered: %v", rows)
	}
}

func TestSaveAutoReplyRoundTrip(t *testing.T) {
	a := autoReplyTestApp(t)
	ctx := context.Background()
	settings, err := a.loadAutoReply(ctx, autoReplyOwner)
	if err != nil || settings.Enabled {
		t.Fatalf("unexpected defaults: %+v err=%v", settings, err)
	}
	want := autoReplySettings{Enabled: true, Subject: "会议", Body: "稍后回复", StartAt: 100, EndAt: 200}
	if err := a.saveAutoReply(ctx, autoReplyOwner, want); err != nil {
		t.Fatal(err)
	}
	if err := a.saveAutoReply(ctx, autoReplyOwner, want); err != nil {
		t.Fatalf("second save failed: %v", err)
	}
	got, err := a.loadAutoReply(ctx, autoReplyOwner)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("round trip mismatch: %+v", got)
	}
}
