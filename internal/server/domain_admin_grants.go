package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// domainAdminGrant is one domain administrator assignment. Config grants come
// from HARBOR_DOMAIN_ADMINS and cannot be edited here; ui grants live in the
// database.
type domainAdminGrant struct {
	Address   string `json:"address"`
	Domain    string `json:"domain"`
	CreatedAt int64  `json:"createdAt,omitempty"`
	CreatedBy string `json:"createdBy,omitempty"`
	Source    string `json:"source"`
}

// domainScopes merges the environment grants with the assignments recorded in
// the database, so both sources grant the same access.
// domainScopes merges the environment grants with the cached database grants.
// The cache is refreshed on startup and after every change, so the mailbox
// release checks never query inside a transaction.
func (a *app) domainScopes(ctx context.Context, actor string) map[string]bool {
	scope := make(map[string]bool, len(a.domainAdmins[actor]))
	for domain := range a.domainAdmins[actor] {
		scope[domain] = true
	}
	a.domainAdminMu.RLock()
	for domain := range a.domainAdminCache[actor] {
		scope[domain] = true
	}
	a.domainAdminMu.RUnlock()
	return scope
}

// reloadDomainAdmins refreshes the cached database grants. It is called on
// startup and after each grant or revoke.
func (a *app) reloadDomainAdmins(ctx context.Context) {
	rows, err := a.db.QueryContext(ctx, `SELECT address, domain FROM domain_admins`)
	if err != nil {
		log.Printf("load domain administrators: %v", err)
		return
	}
	defer rows.Close()
	cache := make(map[string]map[string]bool)
	for rows.Next() {
		var address, domain string
		if err := rows.Scan(&address, &domain); err != nil {
			log.Printf("load domain administrators: %v", err)
			return
		}
		if cache[address] == nil {
			cache[address] = make(map[string]bool)
		}
		cache[address][domain] = true
	}
	a.domainAdminMu.Lock()
	a.domainAdminCache = cache
	a.domainAdminMu.Unlock()
}

func (a *app) adminDomainAdmins(w http.ResponseWriter, r *http.Request, actor string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	grants := make([]domainAdminGrant, 0, len(a.domainAdmins))
	for address, scope := range a.domainAdmins {
		for domain := range scope {
			grants = append(grants, domainAdminGrant{Address: address, Domain: domain, Source: "config"})
		}
	}
	rows, err := a.db.QueryContext(ctx, `SELECT address, domain, created_at, created_by FROM domain_admins`)
	if err != nil {
		letterError(w, err)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var grant domainAdminGrant
		if err := rows.Scan(&grant.Address, &grant.Domain, &grant.CreatedAt, &grant.CreatedBy); err != nil {
			letterError(w, err)
			return
		}
		grant.Source = "ui"
		grants = append(grants, grant)
	}
	if err := rows.Err(); err != nil {
		letterError(w, err)
		return
	}
	slices.SortFunc(grants, func(left, right domainAdminGrant) int {
		if order := strings.Compare(left.Address, right.Address); order != 0 {
			return order
		}
		return strings.Compare(left.Domain, right.Domain)
	})
	reply(w, http.StatusOK, map[string]any{"grants": grants})
}

func (a *app) adminGrantDomainAdmin(w http.ResponseWriter, r *http.Request, actor string) {
	var body struct {
		Address string `json:"address"`
		Domain  string `json:"domain"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "请求格式不正确")
		return
	}
	address := strings.ToLower(strings.TrimSpace(body.Address))
	domain := strings.ToLower(strings.TrimSpace(body.Domain))
	if address == "" || domain == "" {
		fail(w, http.StatusBadRequest, "账号和域名都不能为空")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	names, err := a.allAccountNames(ctx)
	if err != nil {
		letterError(w, err)
		return
	}
	if !names[address] {
		fail(w, http.StatusBadRequest, "账号不存在")
		return
	}
	if a.admins[address] {
		fail(w, http.StatusBadRequest, "全站管理员已经可以管理所有域名")
		return
	}
	var registered int
	if err := a.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM managed_domains WHERE name=?`, domain).Scan(&registered); err != nil {
		letterError(w, err)
		return
	}
	if registered == 0 {
		fail(w, http.StatusBadRequest, "域名未在后台登记")
		return
	}
	if a.domainAdmins[address][domain] {
		fail(w, http.StatusConflict, "该账号已经是这个域名的管理员")
		return
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		letterError(w, err)
		return
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO domain_admins(address,domain,created_at,created_by) VALUES(?,?,?,?)`,
		address, domain, now, actor); err != nil {
		if uniqueConflict(err) {
			fail(w, http.StatusConflict, "该账号已经是这个域名的管理员")
			return
		}
		letterError(w, err)
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor,target,action,affected,stamp) VALUES(?,?,?,?,?)`,
		actor, address, "domain_admin_grant", domain, now); err != nil {
		letterError(w, err)
		return
	}
	if err := tx.Commit(); err != nil {
		letterError(w, err)
		return
	}
	a.reloadDomainAdmins(ctx)
	reply(w, http.StatusOK, domainAdminGrant{Address: address, Domain: domain, CreatedAt: now, CreatedBy: actor, Source: "ui"})
}

func (a *app) adminRevokeDomainAdmin(w http.ResponseWriter, r *http.Request, actor string) {
	address := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	domain := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	if address == "" || domain == "" {
		fail(w, http.StatusBadRequest, "账号和域名都不能为空")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result, err := a.db.ExecContext(ctx, `DELETE FROM domain_admins WHERE address=? AND domain=?`, address, domain)
	if err != nil {
		letterError(w, err)
		return
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		if a.domainAdmins[address][domain] {
			fail(w, http.StatusConflict, "这条授权由环境变量固定，需要修改 HARBOR_DOMAIN_ADMINS")
			return
		}
		fail(w, http.StatusNotFound, "授权不存在")
		return
	}
	a.reloadDomainAdmins(ctx)
	if _, err := a.db.ExecContext(ctx, `INSERT INTO admin_account_actions(actor,target,action,affected,stamp) VALUES(?,?,?,?,?)`,
		actor, address, "domain_admin_revoke", domain, time.Now().Unix()); err != nil {
		log.Printf("record domain administrator revoke: %v", err)
	}
	reply(w, http.StatusOK, map[string]bool{"revoked": true})
}

