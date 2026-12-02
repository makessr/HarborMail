package server

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"time"
)

// quarantineRetentionDays reports how long quarantined mail is kept. Zero
// disables automatic expiry so an operator can keep the queue for review.
func (a *app) quarantineRetentionDays() int {
	value := env("HARBOR_QUARANTINE_RETENTION_DAYS", "30")
	days, err := strconv.Atoi(value)
	if err != nil || days < 0 {
		log.Printf("HARBOR_QUARANTINE_RETENTION_DAYS must be a non-negative integer, using 30")
		return 30
	}
	return days
}

// purgeQuarantine removes quarantined messages older than the retention window
// and returns how many rows were deleted.
func (a *app) purgeQuarantine(ctx context.Context, days int) (int64, error) {
	if days <= 0 {
		return 0, nil
	}
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	result, err := a.db.ExecContext(ctx, `DELETE FROM inbound_quarantine WHERE stamp < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// runQuarantineRetention expires quarantined mail once per hour.
func (a *app) runQuarantineRetention(ctx context.Context) {
	days := a.quarantineRetentionDays()
	if days <= 0 {
		log.Print("Quarantine retention is disabled; quarantined mail is kept until capacity is reached")
		return
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			count, err := a.purgeQuarantine(ctx, days)
			if err != nil {
				log.Printf("expire quarantined mail: %v", err)
				continue
			}
			if count > 0 {
				log.Printf("expired %d quarantined messages older than %d days", count, days)
			}
		}
	}
}

func (a *app) adminPurgeQuarantine(w http.ResponseWriter, r *http.Request, actor string) {
	days := a.quarantineRetentionDays()
	if days <= 0 {
		fail(w, 400, "隔离邮件保留期已关闭，请先设置 HARBOR_QUARANTINE_RETENTION_DAYS")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	count, err := a.purgeQuarantine(ctx, days)
	if letterError(w, err) {
		return
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO admin_account_actions(actor,target,action,affected,stamp) VALUES(?,?,?,?,?)`,
		actor, "quarantine", "quarantine_expire", count, time.Now().Unix()); err != nil {
		log.Printf("record quarantine expiry: %v", err)
	}
	reply(w, http.StatusOK, map[string]any{"deleted": count, "retentionDays": days})
}
