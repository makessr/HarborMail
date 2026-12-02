package server

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Inbound rules are a small, explicit policy layer in front of the spam
// scanner: an allow entry skips scanning for a sender or a peer address, a
// block entry refuses the message before it reaches any mailbox. They are
// deliberately separate from per-user mail rules, which move or label mail
// after it was accepted.

const (
	inboundRuleAllow = "allow"
	inboundRuleBlock = "block"

	inboundRuleAddress = "address"
	inboundRuleDomain  = "domain"
	inboundRuleIP      = "ip"

	inboundRuleMaxEntries = 2000
	inboundRuleMaxNote    = 200
)

type inboundRule struct {
	ID          int64  `json:"id"`
	PatternType string `json:"patternType"`
	Pattern     string `json:"pattern"`
	Action      string `json:"action"`
	Note        string `json:"note"`
	CreatedAt   int64  `json:"createdAt"`
	CreatedBy   string `json:"createdBy"`
}

// normalizeInboundRule validates the submitted pattern and returns the
// canonical form that is stored and compared at delivery time.
func normalizeInboundRule(patternType, pattern, action string) (string, string, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	switch action {
	case inboundRuleAllow, inboundRuleBlock:
	default:
		return "", "", errors.New("规则动作只能是放行或拦截")
	}
	pattern = strings.TrimSpace(pattern)
	switch strings.ToLower(strings.TrimSpace(patternType)) {
	case inboundRuleAddress:
		address, err := address(pattern)
		if err != nil {
			return "", "", errors.New("发件地址格式不正确")
		}
		return inboundRuleAddress, strings.ToLower(address), nil
	case inboundRuleDomain:
		domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(pattern), "."))
		if !validInboundDomain(domain) {
			return "", "", errors.New("域名格式不正确")
		}
		return inboundRuleDomain, domain, nil
	case inboundRuleIP:
		ip := net.ParseIP(strings.TrimSpace(pattern))
		if ip == nil {
			return "", "", errors.New("IP 地址格式不正确")
		}
		return inboundRuleIP, ip.String(), nil
	}
	return "", "", errors.New("规则类型只能是地址、域名或 IP")
}

// validInboundDomain accepts a dotted domain whose labels are each valid.
func validInboundDomain(domain string) bool {
	if domain == "" || len(domain) > 253 {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if !domainLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// inboundRuleDecision looks up the rules that apply to one message. Allow wins
// over block so a single trusted sender can be carved out of a blocked domain.
func (a *app) inboundRuleDecision(ctx context.Context, sender, peer string) (string, error) {
	sender = strings.ToLower(strings.TrimSpace(sender))
	domain := ""
	if index := strings.LastIndex(sender, "@"); index >= 0 {
		domain = strings.TrimSuffix(sender[index+1:], ".")
	}
	peer = strings.TrimSpace(peer)
	if sender == "" && peer == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT action FROM inbound_rules
		WHERE (pattern_type='address' AND pattern=?) OR (pattern_type='domain' AND pattern=?)
			OR (pattern_type='ip' AND pattern=?)`, sender, domain, peer)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	decision := ""
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			return "", err
		}
		if action == inboundRuleAllow {
			return inboundRuleAllow, nil
		}
		if action == inboundRuleBlock {
			decision = inboundRuleBlock
		}
	}
	return decision, rows.Err()
}

func sessionPeerIP(conn interface{ RemoteAddr() net.Addr }) string {
	if conn == nil {
		return ""
	}
	if host, _, err := net.SplitHostPort(conn.RemoteAddr().String()); err == nil {
		return host
	}
	return ""
}

// peerAddress returns the SMTP client address for rule matching. Synthetic
// deliveries in tests have no connection and simply match no IP rule.
func (s *delivery) peerAddress() string {
	if s.conn == nil {
		return ""
	}
	conn := s.conn.Conn()
	if conn == nil {
		return ""
	}
	return sessionPeerIP(conn)
}

func (a *app) adminInboundRules(w http.ResponseWriter, r *http.Request, _ string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT id,pattern_type,pattern,action,note,created_at,created_by
		FROM inbound_rules ORDER BY pattern_type,pattern`)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "无法读取过滤规则，请稍后刷新")
		return
	}
	defer rows.Close()
	rules := make([]inboundRule, 0)
	for rows.Next() {
		var rule inboundRule
		if err := rows.Scan(&rule.ID, &rule.PatternType, &rule.Pattern, &rule.Action,
			&rule.Note, &rule.CreatedAt, &rule.CreatedBy); err != nil {
			fail(w, http.StatusServiceUnavailable, "无法读取过滤规则，请稍后刷新")
			return
		}
		rules = append(rules, rule)
	}
	if rows.Err() != nil {
		fail(w, http.StatusServiceUnavailable, "无法读取过滤规则，请稍后刷新")
		return
	}
	reply(w, http.StatusOK, map[string]any{"rules": rules})
}

func (a *app) adminChangeInboundRule(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct {
		ID          int64  `json:"id"`
		PatternType string `json:"patternType"`
		Pattern     string `json:"pattern"`
		Action      string `json:"action"`
		Note        string `json:"note"`
	}
	if !decode(w, r, &input) {
		return
	}
	note := strings.TrimSpace(input.Note)
	if len([]rune(note)) > inboundRuleMaxNote {
		fail(w, http.StatusBadRequest, "备注最多 200 个字符")
		return
	}
	patternType, pattern, err := normalizeInboundRule(input.PatternType, input.Pattern, input.Action)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "无法保存过滤规则，请稍后重试")
		return
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbound_rules`).Scan(&count); err != nil {
		fail(w, http.StatusServiceUnavailable, "无法保存过滤规则，请稍后重试")
		return
	}
	if input.ID == 0 && count >= inboundRuleMaxEntries {
		fail(w, http.StatusUnprocessableEntity, "过滤规则最多 2000 条，请先清理")
		return
	}
	if input.ID == 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO inbound_rules(pattern_type,pattern,action,note,created_at,created_by)
			VALUES(?,?,?,?,?,?)`, patternType, pattern, input.Action, note, time.Now().Unix(), actor)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE inbound_rules SET pattern_type=?,pattern=?,action=?,note=? WHERE id=?`,
			patternType, pattern, input.Action, note, input.ID)
	}
	if uniqueConflict(err) {
		fail(w, http.StatusConflict, "同名规则已存在")
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "无法保存过滤规则，请稍后重试")
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor,target,action,affected,stamp)
		VALUES(?,?,?,?,?)`, actor, pattern, "inbound-rule", input.Action, time.Now().Unix()); err != nil {
		fail(w, http.StatusServiceUnavailable, "无法保存过滤规则，请稍后重试")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusServiceUnavailable, "无法保存过滤规则，请稍后重试")
		return
	}
	reply(w, http.StatusOK, map[string]any{"saved": true})
}

func (a *app) adminDeleteInboundRule(w http.ResponseWriter, r *http.Request, actor string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "规则编号无效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "无法删除过滤规则，请稍后重试")
		return
	}
	defer tx.Rollback()
	var pattern string
	if err := tx.QueryRowContext(ctx, `SELECT pattern FROM inbound_rules WHERE id=?`, id).Scan(&pattern); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, http.StatusNotFound, "规则不存在")
			return
		}
		fail(w, http.StatusServiceUnavailable, "无法删除过滤规则，请稍后重试")
		return
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM inbound_rules WHERE id=?`, id); err != nil {
		fail(w, http.StatusServiceUnavailable, "无法删除过滤规则，请稍后重试")
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor,target,action,affected,stamp)
		VALUES(?,?,?,?,?)`, actor, pattern, "inbound-rule", "removed", time.Now().Unix()); err != nil {
		fail(w, http.StatusServiceUnavailable, "无法删除过滤规则，请稍后重试")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusServiceUnavailable, "无法删除过滤规则，请稍后重试")
		return
	}
	reply(w, http.StatusOK, map[string]any{"removed": true})
}
