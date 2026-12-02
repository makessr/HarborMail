package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// autoReplySettings is the vacation responder of one mailbox. The window is
// optional: zero values mean "always on while enabled".
type autoReplySettings struct {
	Enabled bool   `json:"enabled"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
	StartAt int64  `json:"startAt"`
	EndAt   int64  `json:"endAt"`
}

const (
	autoReplyMaxSubject = 200
	autoReplyMaxBody    = 4000
	// autoReplyThrottle keeps one correspondent from looping with us. The
	// standard recommends at least a day between replies to one sender.
	autoReplyThrottle = 20 * time.Hour
)

// loadAutoReply returns the stored settings, or the disabled defaults.
func (a *app) loadAutoReply(ctx context.Context, owner string) (autoReplySettings, error) {
	var (
		settings autoReplySettings
		enabled  int
	)
	err := a.db.QueryRowContext(ctx, `SELECT enabled, subject, body, start_at, end_at FROM auto_replies WHERE owner=?`, owner).
		Scan(&enabled, &settings.Subject, &settings.Body, &settings.StartAt, &settings.EndAt)
	if errors.Is(err, sql.ErrNoRows) {
		return autoReplySettings{}, nil
	}
	if err != nil {
		return autoReplySettings{}, err
	}
	settings.Enabled = enabled == 1
	return settings, nil
}

func (a *app) saveAutoReply(ctx context.Context, owner string, settings autoReplySettings) error {
	enabled := 0
	if settings.Enabled {
		enabled = 1
	}
	_, err := a.db.ExecContext(ctx, `INSERT INTO auto_replies(owner,enabled,subject,body,start_at,end_at,updated_at)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(owner) DO UPDATE SET enabled=excluded.enabled, subject=excluded.subject,
		body=excluded.body, start_at=excluded.start_at, end_at=excluded.end_at, updated_at=excluded.updated_at`,
		owner, enabled, settings.Subject, settings.Body, settings.StartAt, settings.EndAt, time.Now().Unix())
	if err != nil {
		// MySQL has no ON CONFLICT clause; fall back to update-then-insert.
		res, updateErr := a.db.ExecContext(ctx, `UPDATE auto_replies SET enabled=?, subject=?, body=?,
			start_at=?, end_at=?, updated_at=? WHERE owner=?`,
			enabled, settings.Subject, settings.Body, settings.StartAt, settings.EndAt, time.Now().Unix(), owner)
		if updateErr != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected > 0 {
			return nil
		}
		_, err = a.db.ExecContext(ctx, `INSERT INTO auto_replies(owner,enabled,subject,body,start_at,end_at,updated_at)
			VALUES(?,?,?,?,?,?,?)`,
			owner, enabled, settings.Subject, settings.Body, settings.StartAt, settings.EndAt, time.Now().Unix())
	}
	return err
}

// autoReplyDuring reports whether the window allows a reply at now.
func (s autoReplySettings) autoReplyDuring(now int64) bool {
	if !s.Enabled {
		return false
	}
	if s.StartAt > 0 && now < s.StartAt {
		return false
	}
	if s.EndAt > 0 && now >= s.EndAt {
		return false
	}
	return true
}

// autoReplyGuard reports whether the incoming message carries a header that
// forbids automatic responses.
func autoReplyGuard(raw []byte) bool {
	header := raw
	if end := bytes.Index(header, []byte("\r\n\r\n")); end >= 0 {
		header = header[:end]
	} else if end := bytes.Index(header, []byte("\n\n")); end >= 0 {
		header = header[:end]
	}
	lower := strings.ToLower(string(header))
	for _, marker := range []string{
		"\nauto-submitted:", "\r\nauto-submitted:",
		"\nprecedence: bulk", "\r\nprecedence: bulk",
		"\nprecedence: list", "\r\nprecedence: list",
		"\nprecedence: junk", "\r\nprecedence: junk",
		"\nlist-id:", "\r\nlist-id:",
		"\nx-auto-response-suppress:", "\r\nx-auto-response-suppress:",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// maybeAutoReply enqueues a vacation response for one delivered message. It
// never blocks delivery: every failure is logged and dropped.
func (a *app) maybeAutoReply(ctx context.Context, owner, sender string, m letter, raw []byte) {
	if sender == "" || sender == owner {
		return
	}
	if autoReplyGuard(raw) {
		return
	}
	settings, err := a.loadAutoReply(ctx, owner)
	if err != nil {
		log.Print("auto reply settings: ", err)
		return
	}
	now := time.Now()
	if !settings.autoReplyDuring(now.Unix()) {
		return
	}
	var last int64
	err = a.db.QueryRowContext(ctx, `SELECT sent_at FROM auto_reply_log WHERE owner=? AND recipient=?`,
		owner, sender).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		log.Print("auto reply log: ", err)
		return
	}
	if last > 0 && now.Sub(time.Unix(last, 0)) < autoReplyThrottle {
		return
	}
	subject := strings.TrimSpace(settings.Subject)
	if subject == "" {
		subject = "自动回复"
	}
	if m.Subject != "" {
		subject = subject + ": " + m.Subject
	}
	if len([]rune(subject)) > autoReplyMaxSubject {
		subject = string([]rune(subject)[:autoReplyMaxSubject])
	}
	body := strings.TrimSpace(settings.Body)
	if body == "" {
		body = "我现在不方便查看邮件，稍后回复。" 
	}
	reply := letter{
		From:      owner,
		To:        sender,
		Subject:   subject,
		Body:      body,
		Date:      now.Unix(),
		autoReply: true,
	}
	payload, err := encodeLetter(reply, a.domain, nil)
	if err != nil {
		log.Print("auto reply encode: ", err)
		return
	}
	if _, err := a.enqueue(reply, payload); err != nil {
		log.Print("auto reply enqueue: ", err)
		return
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO auto_reply_log(owner,recipient,sent_at) VALUES(?,?,?)
		ON DUPLICATE KEY UPDATE sent_at=VALUES(sent_at)`, owner, sender, now.Unix()); err != nil {
		if _, fallback := a.db.ExecContext(ctx, `UPDATE auto_reply_log SET sent_at=? WHERE owner=? AND recipient=?`,
			now.Unix(), owner, sender); fallback == nil {
			_, _ = a.db.ExecContext(ctx, `INSERT INTO auto_reply_log(owner,recipient,sent_at) VALUES(?,?,?)`,
				owner, sender, now.Unix())
		}
	}
}

func (a *app) getAutoReply(w http.ResponseWriter, r *http.Request, owner string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	settings, err := a.loadAutoReply(ctx, owner)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法读取自动回复设置")
		return
	}
	reply(w, http.StatusOK, settings)
}

func (a *app) putAutoReply(w http.ResponseWriter, r *http.Request, owner string) {
	var input autoReplySettings
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&input); err != nil {
		fail(w, http.StatusBadRequest, "请求内容不是有效的 JSON")
		return
	}
	input.Subject = strings.TrimSpace(input.Subject)
	input.Body = strings.TrimSpace(input.Body)
	if len([]rune(input.Subject)) > autoReplyMaxSubject {
		fail(w, http.StatusBadRequest, "主题过长")
		return
	}
	if len([]rune(input.Body)) > autoReplyMaxBody {
		fail(w, http.StatusBadRequest, "正文过长")
		return
	}
	if input.StartAt > 0 && input.EndAt > 0 && input.EndAt <= input.StartAt {
		fail(w, http.StatusBadRequest, "结束时间必须晚于开始时间")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := a.saveAutoReply(ctx, owner, input); err != nil {
		log.Print("save auto reply: ", err)
		fail(w, http.StatusInternalServerError, "无法保存自动回复设置")
		return
	}
	reply(w, http.StatusOK, input)
}
