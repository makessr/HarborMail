package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Admin alerts turn the silent failure modes of a deployment (mailbox nearly
// full, queue backing up, scanner unreachable, backups stale) into mail to the
// global administrators. Conditions are re-evaluated on a timer; a condition
// that stays active is repeated at most every alertRepeat.
const (
	alertRepeat         = 6 * time.Hour
	alertQueueDepth     = 200
	alertQueueWait      = 5 * time.Minute
	alertCheckInterval  = time.Minute
	alertStorageEvery   = 15 // ticks between storage scans
	alertStartupDelay   = 20 * time.Second
	alertBackupStale    = 36 * time.Hour
	alertScannerWindow  = 15 * time.Minute
	alertKindStorage    = "storage"
	alertKindQueue      = "queue"
	alertKindScanner    = "scanner"
	alertKindBackup     = "backup"
	alertMaxDetailRunes = 500
)

type adminAlert struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Subject   string `json:"subject"`
	Detail    string `json:"detail"`
	FirstSeen int64  `json:"firstSeen"`
	LastSeen  int64  `json:"lastSeen"`
	LastSent  int64  `json:"lastSent"`
}

type alertCondition struct {
	kind    string
	subject string
	detail  string
}

// scanHealth remembers the last inbound scanner failure so the alert evaluator
// can warn without reading the process log.
var scanHealth struct {
	mu        sync.Mutex
	lastError time.Time
	detail    string
}

func recordScanFailure(detail string) {
	scanHealth.mu.Lock()
	defer scanHealth.mu.Unlock()
	scanHealth.lastError = time.Now()
	scanHealth.detail = strings.ToValidUTF8(detail, "?")
}

func scanFailureWithin(window time.Duration) (string, bool) {
	scanHealth.mu.Lock()
	defer scanHealth.mu.Unlock()
	if scanHealth.lastError.IsZero() || time.Since(scanHealth.lastError) > window {
		return "", false
	}
	return scanHealth.detail, true
}

func alertsEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("HARBOR_ALERTS"))) {
	case "off", "false", "0", "no":
		return false
	default:
		return true
	}
}

func (a *app) runAlerts(ctx context.Context) {
	if !alertsEnabled() {
		log.Print("Admin alerts are disabled by HARBOR_ALERTS")
		return
	}
	timer := time.NewTimer(alertStartupDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	ticker := time.NewTicker(alertCheckInterval)
	defer ticker.Stop()
	tick := 0
	for {
		a.evaluateAlerts(ctx, tick%alertStorageEvery == 0)
		tick++
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *app) evaluateAlerts(ctx context.Context, withStorage bool) {
	conditions, err := a.alertConditions(ctx, withStorage)
	if err != nil {
		if ctx.Err() == nil {
			log.Print("Admin alerts: ", err)
		}
		return
	}
	active := make(map[string]bool, len(conditions))
	for _, condition := range conditions {
		active[condition.kind+"\x00"+condition.subject] = true
		if err := a.recordAlert(ctx, condition); err != nil && ctx.Err() == nil {
			log.Print("Admin alerts: ", err)
		}
	}
	if err := a.retireAlerts(ctx, active); err != nil && ctx.Err() == nil {
		log.Print("Admin alerts: ", err)
	}
}

func (a *app) alertConditions(ctx context.Context, withStorage bool) ([]alertCondition, error) {
	var conditions []alertCondition
	queue, err := a.queueAlert(ctx)
	if err != nil {
		return nil, err
	}
	if queue != nil {
		conditions = append(conditions, *queue)
	}
	if detail, failed := scanFailureWithin(alertScannerWindow); failed {
		conditions = append(conditions, alertCondition{
			kind: alertKindScanner, subject: "来信扫描接口失败",
			detail: "最近 15 分钟内有邮件因扫描接口不可用或返回不完整而降级处理。" + describeScanFailure(detail),
		})
	}
	if backup, err := a.backupAlert(); err != nil {
		return nil, err
	} else if backup != nil {
		conditions = append(conditions, *backup)
	}
	if withStorage {
		storage, err := a.storageAlerts(ctx)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, storage...)
	}
	return conditions, nil
}

func describeScanFailure(detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return ""
	}
	return "最近一次错误：" + detail
}

func (a *app) queueAlert(ctx context.Context) (*alertCondition, error) {
	// A paused or recovering outbox is expected to hold mail: that is an
	// operator decision, not a fault worth mailing about.
	if a.outboxIsPaused() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var waiting, oldest int64
	err := a.db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(due),0) FROM outbox
		WHERE state IN ('queued','scheduled','undo','preparing','sending')`).Scan(&waiting, &oldest)
	if err != nil {
		return nil, err
	}
	if waiting == 0 {
		return nil, nil
	}
	waited := time.Duration(0)
	if oldest > 0 {
		waited = time.Since(time.Unix(oldest, 0))
	}
	if waiting < alertQueueDepth && waited < alertQueueWait {
		return nil, nil
	}
	return &alertCondition{
		kind: alertKindQueue, subject: "投递队列积压",
		detail: fmt.Sprintf("队列中有 %d 封邮件等待处理，最久已等待 %s。可在投递队列页查看并重试。",
			waiting, humanDuration(waited)),
	}, nil
}

func (a *app) backupAlert() (*alertCondition, error) {
	path := strings.TrimSpace(os.Getenv("HARBOR_BACKUP_STATUS_FILE"))
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return &alertCondition{
			kind: alertKindBackup, subject: "备份验证状态缺失",
			detail: fmt.Sprintf("未找到备份状态文件 %s，最近一次备份验证无法确认。", path),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	if age := time.Since(info.ModTime()); age > alertBackupStale {
		return &alertCondition{
			kind: alertKindBackup, subject: "备份长时间未验证",
			detail: fmt.Sprintf("上次写入备份状态至今 %s，超过 %s 的预期间隔。", humanDuration(age), humanDuration(alertBackupStale)),
		}, nil
	}
	return nil, nil
}

func (a *app) storageAlerts(ctx context.Context) ([]alertCondition, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT a.owner,a.threshold_mib,
		COALESCE((SELECT SUM(LENGTH(raw)) FROM letters l WHERE l.owner=a.owner),0)
		+ COALESCE((SELECT SUM(LENGTH(raw)) FROM outbox o WHERE o.sender=a.owner),0)
		FROM mailbox_storage_alerts a WHERE a.threshold_mib>0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var conditions []alertCondition
	for rows.Next() {
		var owner string
		var threshold, used int64
		if err := rows.Scan(&owner, &threshold, &used); err != nil {
			return nil, err
		}
		if storageAlertState(used, threshold) != "reached" {
			continue
		}
		conditions = append(conditions, alertCondition{
			kind: alertKindStorage, subject: owner,
			detail: fmt.Sprintf("%s 已使用 %s，达到设定的 %s MiB 阈值。可清理邮件或调高阈值。",
				owner, humanBytes(used), humanBytes(threshold<<20)),
		})
	}
	return conditions, rows.Err()
}

// recordAlert inserts or refreshes the alert row and mails the administrators
// when the condition is new or the previous notice is older than alertRepeat.
func (a *app) recordAlert(ctx context.Context, condition alertCondition) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	now := time.Now().Unix()
	detail := truncateRunes(condition.detail, alertMaxDetailRunes)
	var (
		id       int64
		lastSent int64
	)
	err := a.db.QueryRowContext(ctx,
		`SELECT id,last_sent FROM admin_alerts WHERE kind=? AND subject=?`,
		condition.kind, condition.subject).Scan(&id, &lastSent)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		result, insertErr := a.db.ExecContext(ctx,
			`INSERT INTO admin_alerts(kind,subject,detail,first_seen,last_seen,last_sent) VALUES(?,?,?,?,?,0)`,
			condition.kind, condition.subject, detail, now, now)
		if insertErr != nil {
			return insertErr
		}
		if id, err = result.LastInsertId(); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if _, err := a.db.ExecContext(ctx,
			`UPDATE admin_alerts SET detail=?,last_seen=? WHERE id=?`, detail, now, id); err != nil {
			return err
		}
	}
	if lastSent != 0 && now-lastSent < int64(alertRepeat/time.Second) {
		return nil
	}
	if err := a.mailAlert(ctx, condition, detail); err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, `UPDATE admin_alerts SET last_sent=? WHERE id=?`, now, id)
	return err
}

func (a *app) retireAlerts(ctx context.Context, active map[string]bool) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT id,kind,subject FROM admin_alerts`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var expired []int64
	for rows.Next() {
		var id int64
		var kind, subject string
		if err := rows.Scan(&id, &kind, &subject); err != nil {
			return err
		}
		if !active[kind+"\x00"+subject] {
			expired = append(expired, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, id := range expired {
		if _, err := a.db.ExecContext(ctx, `DELETE FROM admin_alerts WHERE id=?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) mailAlert(ctx context.Context, condition alertCondition, detail string) error {
	admins, err := a.adminRoleSet(ctx, a.db)
	if err != nil {
		return err
	}
	recipients := make([]string, 0, len(admins)+1)
	for admin := range admins {
		recipients = append(recipients, admin)
	}
	sort.Strings(recipients)
	fallback := ""
	if len(recipients) == 0 {
		fallback = a.postmasterMailbox(ctx)
		if fallback == "" {
			log.Print("Admin alert skipped: no administrator account and no postmaster mailbox to notify")
			return nil
		}
		log.Printf("Admin alert routed to %s: no administrator account is configured", fallback)
		recipients = []string{fallback}
	}
	subject := "[Harbor Mail] " + condition.subject
	if condition.kind == alertKindStorage {
		subject = "[Harbor Mail] 邮箱存储达到阈值：" + condition.subject
	}
	body := fmt.Sprintf("时间：%s\n主机：%s\n\n%s\n\n此邮件由 Harbor Mail 自动发送，处理完成后告警会自动消失。设置 HARBOR_ALERTS=off 可关闭这类通知。",
		time.Now().Format("2006-01-02 15:04:05 -0700"), a.domain, detail)
	var sent int
	for _, admin := range recipients {
		if err := a.deliverAlertMessage(ctx, admin, subject, body); err != nil {
			if isQuotaExceeded(err) {
				log.Printf("Admin alert to %s skipped: mailbox full", admin)
				continue
			}
			return err
		}
		sent++
	}
	if sent == 0 && fallback == "" {
		// Every administrator mailbox refused the message (usually a full
		// quota); postmaster@ is the last place a deployment can still see it.
		if postmaster := a.postmasterMailbox(ctx); postmaster != "" {
			if err := a.deliverAlertMessage(ctx, postmaster, subject, body); err == nil {
				log.Printf("Admin alert delivered to %s after administrator mailboxes refused it", postmaster)
				return nil
			}
		}
		log.Print("Admin alert could not be delivered: no administrator mailbox accepted it")
	}
	return nil
}

// postmasterMailbox returns postmaster@<domain> when that address really is a
// mailbox in this deployment. Alerts fall back to it so a server without an
// explicit administrator account still surfaces problems.
func (a *app) postmasterMailbox(ctx context.Context) string {
	address := "postmaster@" + a.domain
	if _, ok := a.accounts[address]; ok {
		return address
	}
	var retired int
	if err := a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mailbox_retirements WHERE owner=?`, address).Scan(&retired); err == nil && retired > 0 {
		return ""
	}
	var managed int
	if err := a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM managed_accounts WHERE email=?`, address).Scan(&managed); err != nil || managed == 0 {
		return ""
	}
	return address
}

func (a *app) deliverAlertMessage(ctx context.Context, owner, subject, body string) error {
	message := letter{
		From: "postmaster@" + a.domain, To: owner, Subject: subject,
		Date: time.Now().Unix(), Body: body, Read: false,
	}
	raw, err := encodeLetter(message, a.domain, nil)
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockIMAPUIDs(ctx, tx); err != nil {
		return err
	}
	if err := insert(ctx, tx, owner, message, "inbox", raw); err != nil {
		return err
	}
	return a.commitMailbox(tx, owner)
}

// adminAlerts lists the conditions that are currently active. It is polled by
// the overview page so an administrator sees the same state that was mailed.
func (a *app) adminAlerts(w http.ResponseWriter, r *http.Request, _ string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx,
		`SELECT id,kind,subject,detail,first_seen,last_seen,last_sent FROM admin_alerts ORDER BY kind,subject`)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "无法读取告警，请稍后刷新")
		return
	}
	defer rows.Close()
	alerts := make([]adminAlert, 0)
	for rows.Next() {
		var alert adminAlert
		if err := rows.Scan(&alert.ID, &alert.Kind, &alert.Subject, &alert.Detail,
			&alert.FirstSeen, &alert.LastSeen, &alert.LastSent); err != nil {
			fail(w, http.StatusServiceUnavailable, "无法读取告警，请稍后刷新")
			return
		}
		alerts = append(alerts, alert)
	}
	if rows.Err() != nil {
		fail(w, http.StatusServiceUnavailable, "无法读取告警，请稍后刷新")
		return
	}
	reply(w, http.StatusOK, map[string]any{"alerts": alerts, "enabled": alertsEnabled()})
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit-1]) + "…"
}

func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	if d < 48*time.Hour {
		return fmt.Sprintf("%.1f 小时", d.Hours())
	}
	return fmt.Sprintf("%.1f 天", d.Hours()/24)
}

func humanBytes(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for value := size / unit; value >= unit && exp < 4; value /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(div), "KMGTP"[exp])
}
