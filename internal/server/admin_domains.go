package server

import (
	"context"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
)

type adminDomain struct {
	Name     string `json:"name"`
	Accounts int    `json:"accounts"`
	Aliases  int    `json:"aliases"`
	Managed  bool   `json:"managed"`
	CatchAll string `json:"catchAll"`
}

func emailDomain(email string) string {
	_, domain, _ := strings.Cut(email, "@")
	return strings.TrimSuffix(strings.ToLower(domain), ".")
}

func (a *app) adminDomains(ctx context.Context, names map[string]bool, aliases map[string]string) ([]adminDomain, error) {
	counts := make(map[string]adminDomain)
	rows, err := a.db.QueryContext(ctx, `SELECT name, catch_all FROM managed_domains`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, catchAll string
		if err := rows.Scan(&name, &catchAll); err != nil {
			return nil, err
		}
		counts[name] = adminDomain{Name: name, Managed: true, CatchAll: catchAll}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for address := range names {
		name := emailDomain(address)
		domain := counts[name]
		domain.Name = name
		domain.Accounts++
		counts[name] = domain
	}
	for address := range aliases {
		name := emailDomain(address)
		domain := counts[name]
		domain.Name = name
		domain.Aliases++
		counts[name] = domain
	}
	domains := make([]adminDomain, 0, len(counts))
	for _, domain := range counts {
		domains = append(domains, domain)
	}
	slices.SortFunc(domains, func(left, right adminDomain) int { return strings.Compare(left.Name, right.Name) })
	return domains, nil
}

func validDNSName(name string) bool {
	if len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !acmeDNSLabel.MatchString(label) {
			return false
		}
	}
	return true
}

var dnsCheckSlots = make(chan struct{}, 4)

func (a *app) adminChangeDomain(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct{ Domain, Action, Password string }
	if !decode(w, r, &input) {
		return
	}
	domain := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(input.Domain)), ".")
	if !strings.Contains(domain, ".") || len("_dmarc."+domain) > 253 || !validDNSName(domain) {
		fail(w, http.StatusBadRequest, "请输入有效的完整域名。国际化域名请使用 Punycode。")
		return
	}
	if input.Action != "domain_add" && input.Action != "domain_remove" {
		fail(w, http.StatusBadRequest, "无效的域名操作")
		return
	}
	if _, err := a.authenticate(actor, input.Password); err != nil {
		if !loginTemporaryError(w, err) {
			fail(w, http.StatusForbidden, "管理员主邮箱密码不正确")
		}
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if letterError(w, err) {
		return
	}
	defer tx.Rollback()
	// Account creation and alias changes take this lock before checking addresses.
	if letterError(w, lockIMAPUIDs(ctx, tx)) ||
		browserSessionError(w, a.lockBrowserSession(ctx, tx, actor, browserSessionDigest(r))) {
		return
	}
	var registered bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_domains WHERE name=?)`, domain).Scan(&registered)
	if letterError(w, err) {
		return
	}
	if input.Action == "domain_add" {
		if registered {
			fail(w, http.StatusConflict, "此域名已登记")
			return
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO managed_domains(name) VALUES(?)`, domain)
		if err == nil && a.dkimCipher != nil && validDKIMDomain(domain) && dkimPrepareError(w, a.prepareDomainDKIM(ctx, tx, domain, actor)) {
			return
		}
	} else {
		inUse, lookupErr := a.domainHasAddresses(ctx, tx, domain)
		if letterError(w, lookupErr) {
			return
		}
		if inUse {
			fail(w, http.StatusConflict, "此域名仍有主邮箱或别名，无法移除")
			return
		}
		if !registered {
			fail(w, http.StatusNotFound, "此域名未在后台登记")
			return
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM domain_dkim_keys WHERE domain=?`, domain); letterError(w, err) {
			return
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM managed_domains WHERE name=?`, domain)
	}
	if letterError(w, err) {
		return
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor,target,action,affected,stamp)
		VALUES(?,?,?,?,?)`, actor, domain, input.Action, 0, time.Now().Unix())
	if letterError(w, err) || letterError(w, tx.Commit()) {
		return
	}
	if input.Action == "domain_add" {
		reply(w, http.StatusCreated, map[string]string{"name": domain})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) domainHasAddresses(ctx context.Context, tx folderQueryer, domain string) (bool, error) {
	for email := range a.accounts {
		if emailDomain(email) == domain {
			removed, err := configuredMailboxRemoved(ctx, tx, email)
			if err != nil || !removed {
				return !removed, err
			}
		}
	}
	for alias, owner := range a.aliases {
		if emailDomain(alias) == domain {
			removed, err := configuredMailboxRemoved(ctx, tx, owner)
			if err != nil || !removed {
				return !removed, err
			}
		}
	}
	pattern := "%@" + domain
	dotted := pattern + "."
	var inUse bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM managed_accounts WHERE email LIKE ? OR email LIKE ?
		UNION ALL SELECT 1 FROM managed_aliases WHERE alias LIKE ? OR alias LIKE ?
	)`, pattern, dotted, pattern, dotted).Scan(&inUse)
	return inUse, err
}

func (a *app) checkAdminDNSDomain(w http.ResponseWriter, ctx context.Context, actor, domain string) bool {
	if !a.canManageDomain(ctx, actor, domain) {
		fail(w, http.StatusForbidden, "当前账号无权管理此域名")
		return false
	}
	names, err := a.allAccountNames(ctx)
	if letterError(w, err) {
		return false
	}
	aliases, err := a.effectiveAliases(ctx, names)
	if letterError(w, err) {
		return false
	}
	domains, err := a.adminDomains(ctx, names, aliases)
	if letterError(w, err) {
		return false
	}
	if !slices.ContainsFunc(domains, func(item adminDomain) bool { return item.Name == domain }) {
		fail(w, http.StatusNotFound, "未配置这个邮件域名")
		return false
	}
	if !validDNSName(domain) || len("_dmarc."+domain) > 253 {
		fail(w, http.StatusBadRequest, "该邮箱域无法作为 DNS 名称查询")
		return false
	}
	return true
}

func (a *app) adminDomainDNS(w http.ResponseWriter, r *http.Request, actor string) {
	domain := strings.ToLower(r.PathValue("domain"))
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if !a.checkAdminDNSDomain(w, ctx, actor, domain) {
		return
	}
	selector := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("selector")))
	if selector == "" {
		var err error
		selector, err = activeDKIMSelector(ctx, a.db, domain)
		if letterError(w, err) {
			return
		}
	}
	dkimName := selector + "._domainkey." + domain
	if selector != "" && (!validDNSName(selector) || len(dkimName) > 253) {
		fail(w, http.StatusBadRequest, "DKIM 选择器格式无效")
		return
	}
	select {
	case dnsCheckSlots <- struct{}{}:
		defer func() { <-dnsCheckSlots }()
	default:
		fail(w, http.StatusTooManyRequests, "DNS 查询繁忙，请稍后再试")
		return
	}

	if r.URL.Query().Get("readiness") == "1" {
		administrator, err := a.isGlobalAdmin(ctx, a.db, actor)
		if letterError(w, err) {
			return
		}
		if administrator {
			reply(w, http.StatusOK, a.checkDomainReadiness(ctx, domain, selector))
			return
		}
	}
	reply(w, http.StatusOK, lookupDomainDNS(ctx, net.DefaultResolver, domain, selector))
}
