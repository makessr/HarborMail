package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"
)

// outboxIsPaused reports whether outbound delivery should stay idle. The
// startup flag and recovery mode always win over the runtime toggle, so an
// operator can never unpause a deliberately drained instance by accident.
func (a *app) outboxIsPaused() bool {
	return a.pauseOutbox || a.recoveryMode || a.outboxPaused.Load()
}

// outboxWait blocks until the queue is unpaused and then hands control to the
// regular wakeup, so resuming takes effect immediately instead of after a poll.
func (a *app) outboxWait(ctx context.Context, due sql.NullInt64, fallback time.Duration) {
	for a.outboxIsPaused() && ctx.Err() == nil {
		var none sql.NullInt64
		a.pauseWakeup.wait(ctx, none, fallback)
	}
	if ctx.Err() != nil {
		return
	}
	a.outboxWakeup.wait(ctx, due, fallback)
}

// outboxStorePaused skips claims while paused so a queued job is never leased.
type outboxStorePaused struct{ outboxStore }

func (s outboxStorePaused) Claim() (*outboxJob, error) {
	if s.app.outboxIsPaused() {
		return nil, nil
	}
	return s.outboxStore.Claim()
}

func (a *app) adminOutboxPause(w http.ResponseWriter, r *http.Request, actor string) {
	settings := map[string]any{
		"paused":   a.outboxIsPaused(),
		"enforced": a.pauseOutbox || a.recoveryMode,
	}
	reply(w, http.StatusOK, settings)
}

func (a *app) adminSetOutboxPause(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct {
		Paused *bool `json:"paused"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&input); err != nil || input.Paused == nil {
		fail(w, http.StatusBadRequest, "请求内容不是有效的 JSON")
		return
	}
	if a.pauseOutbox || a.recoveryMode {
		fail(w, http.StatusConflict, "启动参数或恢复模式已固定暂停状态，请修改环境变量后重启")
		return
	}
	a.outboxPaused.Store(*input.Paused)
	action := "outbox-resume"
	if *input.Paused {
		action = "outbox-pause"
	}
	if _, err := a.db.Exec(`INSERT INTO admin_account_actions(actor,target,action,affected,stamp)
		VALUES(?,?,?,?,?)`, actor, "outbox", action, "", time.Now().Unix()); err != nil {
		log.Print("record outbox pause: ", err)
	}
	if !*input.Paused {
		a.outboxWakeup.notify()
		a.pauseWakeup.notify()
	} else {
		a.pauseWakeup.notify()
	}
	reply(w, http.StatusOK, map[string]any{"paused": a.outboxIsPaused()})
}
