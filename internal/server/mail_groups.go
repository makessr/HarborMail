package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

const mailGroupMemberLimit = 200

// mailGroup is a local address that fans a message out to several mailboxes.
type mailGroup struct {
	Address string   `json:"address"`
	Members []string `json:"members"`
}

type groupQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func mailGroupMembers(ctx context.Context, db groupQueryer, address string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT member FROM mail_group_members WHERE address=? ORDER BY member`, address)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []string
	for rows.Next() {
		var member string
		if err := rows.Scan(&member); err != nil {
			return nil, err
		}
		members = append(members, member)
	}
	return members, rows.Err()
}

func domainCatchAll(ctx context.Context, db groupQueryer, domain string) (string, error) {
	var owner string
	err := db.QueryRowContext(ctx, `SELECT catch_all FROM managed_domains WHERE name=?`, domain).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return owner, nil
}

// destinations resolves one envelope recipient into the mailboxes that receive the
// message: a primary or alias keeps a single destination, a group expands to its
// members, and an unknown local part falls back to the domain catch-all.
func (a *app) destinations(ctx context.Context, db folderQueryer, to string) ([]mailDestination, error) {
	target, err := a.destination(ctx, db, to)
	if err != nil {
		return nil, err
	}
	if target.owner != "" || target.address == "" {
		return []mailDestination{target}, nil
	}
	querier, ok := db.(groupQueryer)
	if !ok {
		return []mailDestination{target}, nil
	}
	members, err := mailGroupMembers(ctx, querier, target.address)
	if err != nil {
		return nil, err
	}
	if len(members) > 0 {
		expanded := make([]mailDestination, 0, len(members))
		for _, member := range members {
			expanded = append(expanded, mailDestination{address: member, owner: member})
		}
		return expanded, nil
	}
	catchAll, err := domainCatchAll(ctx, querier, emailDomain(target.address))
	if err != nil {
		return nil, err
	}
	if catchAll != "" {
		return []mailDestination{{address: target.address, owner: catchAll}}, nil
	}
	return []mailDestination{target}, nil
}

func (a *app) adminMailGroups(w http.ResponseWriter, r *http.Request, _ string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx, `SELECT address FROM mail_groups ORDER BY address`)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法读取邮件组")
		return
	}
	groups := make([]mailGroup, 0, 8)
	var addresses []string
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			rows.Close()
			fail(w, http.StatusInternalServerError, "无法读取邮件组")
			return
		}
		addresses = append(addresses, address)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		fail(w, http.StatusInternalServerError, "无法读取邮件组")
		return
	}
	for _, address := range addresses {
		members, err := mailGroupMembers(ctx, a.db, address)
		if err != nil {
			fail(w, http.StatusInternalServerError, "无法读取邮件组")
			return
		}
		groups = append(groups, mailGroup{Address: address, Members: members})
	}
	reply(w, http.StatusOK, groups)
}

func (a *app) normalizeGroupMembers(ctx context.Context, tx *sql.Tx, members []string) ([]string, error) {
	seen := make(map[string]bool, len(members))
	clean := make([]string, 0, len(members))
	for _, input := range members {
		value := strings.TrimSpace(input)
		if value == "" {
			continue
		}
		member, err := address(value)
		if err != nil {
			return nil, fmt.Errorf("成员 %q 不是有效邮箱地址", value)
		}
		member = strings.ToLower(member)
		if seen[member] {
			continue
		}
		seen[member] = true
		if _, err := a.baseAccountHash(ctx, tx, member); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("成员 %s 不是已存在的邮箱账号", member)
			}
			return nil, err
		}
		clean = append(clean, member)
	}
	if len(clean) == 0 {
		return nil, errors.New("邮件组至少需要一个成员")
	}
	if len(clean) > mailGroupMemberLimit {
		return nil, fmt.Errorf("邮件组最多 %d 个成员", mailGroupMemberLimit)
	}
	sort.Strings(clean)
	return clean, nil
}

func (a *app) adminChangeMailGroup(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct {
		Address string   `json:"address"`
		Members []string `json:"members"`
	}
	if !decode(w, r, &input) {
		return
	}
	group, err := address(strings.TrimSpace(input.Address))
	if err != nil || group == "" {
		fail(w, http.StatusBadRequest, "请输入有效的邮件组地址")
		return
	}
	group = strings.ToLower(group)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法保存邮件组")
		return
	}
	defer tx.Rollback()
	if err := lockIMAPUIDs(ctx, tx); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存邮件组")
		return
	}
	if _, err := a.baseAccountHash(ctx, tx, group); err == nil {
		fail(w, http.StatusConflict, "该地址已经是邮箱账号")
		return
	}
	var registered bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_domains WHERE name=?)`, emailDomain(group)).Scan(&registered); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存邮件组")
		return
	}
	if !registered {
		fail(w, http.StatusBadRequest, "邮件组所在域名尚未在后台登记")
		return
	}
	members, err := a.normalizeGroupMembers(ctx, tx, input.Members)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mail_groups WHERE address=?)`, group).Scan(&exists); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存邮件组")
		return
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_groups(address, created_at) VALUES(?,?)`, group, time.Now().Unix()); err != nil {
			fail(w, http.StatusInternalServerError, "无法保存邮件组")
			return
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_group_members WHERE address=?`, group); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存邮件组")
		return
	}
	for _, member := range members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO mail_group_members(address, member) VALUES(?,?)`, group, member); err != nil {
			fail(w, http.StatusInternalServerError, "无法保存邮件组")
			return
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor, target, action, affected, stamp) VALUES(?,?,?,?,?)`,
		actor, group, "mail_group_save", 1, time.Now().Unix()); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存邮件组")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存邮件组")
		return
	}
	reply(w, http.StatusOK, mailGroup{Address: group, Members: members})
}

func (a *app) adminDeleteMailGroup(w http.ResponseWriter, r *http.Request, actor string) {
	group := strings.ToLower(strings.TrimSpace(r.PathValue("address")))
	if group == "" {
		fail(w, http.StatusBadRequest, "缺少邮件组地址")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法删除邮件组")
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM mail_groups WHERE address=?`, group)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法删除邮件组")
		return
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		fail(w, http.StatusNotFound, "邮件组不存在")
		return
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mail_group_members WHERE address=?`, group); err != nil {
		fail(w, http.StatusInternalServerError, "无法删除邮件组")
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor, target, action, affected, stamp) VALUES(?,?,?,?,?)`,
		actor, group, "mail_group_delete", 1, time.Now().Unix()); err != nil {
		fail(w, http.StatusInternalServerError, "无法删除邮件组")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusInternalServerError, "无法删除邮件组")
		return
	}
	reply(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (a *app) adminDomainCatchAll(w http.ResponseWriter, r *http.Request, actor string) {
	domain := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.PathValue("domain")), "."))
	var input struct {
		CatchAll string `json:"catchAll"`
	}
	if !decode(w, r, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		fail(w, http.StatusInternalServerError, "无法保存默认收件箱")
		return
	}
	defer tx.Rollback()
	var registered bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM managed_domains WHERE name=?)`, domain).Scan(&registered); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存默认收件箱")
		return
	}
	if !registered {
		fail(w, http.StatusNotFound, "该域名未在后台登记")
		return
	}
	catchAll := ""
	if strings.TrimSpace(input.CatchAll) != "" {
		catchAll, err = address(strings.TrimSpace(input.CatchAll))
		if err != nil {
			fail(w, http.StatusBadRequest, "请输入有效的邮箱地址")
			return
		}
		catchAll = strings.ToLower(catchAll)
		if _, err := a.baseAccountHash(ctx, tx, catchAll); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				fail(w, http.StatusBadRequest, "默认收件箱必须是已存在的邮箱账号")
				return
			}
			fail(w, http.StatusInternalServerError, "无法保存默认收件箱")
			return
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE managed_domains SET catch_all=? WHERE name=?`, catchAll, domain); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存默认收件箱")
		return
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor, target, action, affected, stamp) VALUES(?,?,?,?,?)`,
		actor, domain, "domain_catch_all", 1, time.Now().Unix()); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存默认收件箱")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusInternalServerError, "无法保存默认收件箱")
		return
	}
	reply(w, http.StatusOK, map[string]string{"catchAll": catchAll})
}
