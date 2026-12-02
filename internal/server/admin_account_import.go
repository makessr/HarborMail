package server

import (
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"
)

// accountImportLimit caps a single bulk import so one request cannot create an
// unbounded number of mailboxes.
const accountImportLimit = 200

type accountImportRow struct {
	Email    string
	Password string
	Quota    int64
}

type accountImportResult struct {
	Created int      `json:"created"`
	Skipped []string `json:"skipped"`
	Emails  []string `json:"emails"`
}

// parseAccountCSV accepts "email,password[,quota_mib]" with an optional header
// row. Blank lines and lines starting with # are ignored.
func parseAccountCSV(data string) ([]accountImportRow, error) {
	reader := csv.NewReader(strings.NewReader(data))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true
	rows := make([]accountImportRow, 0, 16)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(record) == 0 || strings.HasPrefix(record[0], "#") {
			continue
		}
		email := strings.ToLower(strings.TrimSpace(record[0]))
		if email == "" || email == "email" {
			continue
		}
		if len(record) < 2 {
			return nil, errors.New("每行需要 mail,password 两列")
		}
		row := accountImportRow{Email: email, Password: record[1]}
		if len(record) > 2 {
			value := strings.TrimSpace(record[2])
			if value != "" {
				quota, err := parseQuotaMiB(value)
				if err != nil {
					return nil, err
				}
				row.Quota = quota
			}
		}
		if canonical, err := address(row.Email); err != nil || row.Email != canonical ||
			!validDNSName(emailDomain(row.Email)) {
			return nil, errors.New("邮箱地址无效：" + row.Email)
		}
		if !validNewPrimaryPassword(row.Password) {
			return nil, errors.New("密码须为 12 至 72 字节且不含换行：" + row.Email)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, errors.New("没有可导入的行")
	}
	if len(rows) > accountImportLimit {
		return nil, errors.New("单次最多导入 200 个账号，请分批提交")
	}
	return rows, nil
}

func parseQuotaMiB(value string) (int64, error) {
	quota, err := strconv.ParseInt(value, 10, 64)
	if err != nil || quota < 0 {
		return 0, errors.New("硬配额须为正整数 MiB：" + value)
	}
	return quota, nil
}

// adminExportAccounts returns the managed mailboxes as CSV. Passwords are never
// exported because only their hashes are stored.
func (a *app) adminExportAccounts(w http.ResponseWriter, r *http.Request, actor string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	names, err := a.allAccountNames(ctx)
	if err != nil {
		letterError(w, err)
		return
	}
	quotas := map[string]int64{}
	rows, err := a.db.QueryContext(ctx, `SELECT owner, limit_mib FROM mailbox_quota WHERE limit_mib > 0`)
	if err != nil {
		letterError(w, err)
		return
	}
	for rows.Next() {
		var owner string
		var quota int64
		if rows.Scan(&owner, &quota) == nil {
			quotas[owner] = quota
		}
	}
	rows.Close()

	emails := make([]string, 0, len(names))
	for email := range names {
		if a.canManageDomain(ctx, actor, emailDomain(email)) {
			emails = append(emails, email)
		}
	}
	slices.Sort(emails)

	writer := csv.NewWriter(w)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="harbor-accounts.csv"`)
	_ = writer.Write([]string{"email", "quota_mib"})
	for _, email := range emails {
		quota := ""
		if quotas[email] > 0 {
			quota = strconv.FormatInt(quotas[email], 10)
		}
		_ = writer.Write([]string{email, quota})
	}
	writer.Flush()
}

// adminImportAccounts creates managed mailboxes from CSV. The whole batch is
// atomic: one bad row leaves the mailbox table untouched.
func (a *app) adminImportAccounts(w http.ResponseWriter, r *http.Request, actor string) {
	var input struct {
		Password string `json:"password"`
		CSV      string `json:"csv"`
	}
	if !decode(w, r, &input) {
		return
	}
	rows, err := parseAccountCSV(input.CSV)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if _, err := a.authenticate(actor, input.Password); err != nil {
		if !loginTemporaryError(w, err) {
			fail(w, 403, "管理员主邮箱密码不正确")
		}
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	hashes := make([][]byte, len(rows))
	for i, row := range rows {
		hash, err := hashPrimaryPassword(nil, row.Password)
		if loginTemporaryError(w, err) {
			return
		}
		if letterError(w, err) {
			return
		}
		hashes[i] = hash
	}

	administrator, err := a.isGlobalAdmin(ctx, a.db, actor)
	if letterError(w, err) {
		return
	}
	if !administrator {
		scope := a.domainScopes(ctx, actor)
		for _, row := range rows {
			if !scope[emailDomain(row.Email)] {
				fail(w, http.StatusForbidden, "当前账号无权在该域名创建邮箱："+row.Email)
				return
			}
		}
	}

	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		letterError(w, err)
		return
	}
	defer tx.Rollback()
	if letterError(w, lockIMAPUIDs(ctx, tx)) {
		return
	}

	result := accountImportResult{Skipped: []string{}, Emails: []string{}}
	for i, row := range rows {
		target, err := a.destination(ctx, tx, row.Email)
		switch {
		case errors.Is(err, errMailboxRetired):
			fail(w, 409, "地址已回收，仍在原邮箱保留："+row.Email)
			return
		case errors.Is(err, errDestinationChanged), err == nil && target.owner != "":
			result.Skipped = append(result.Skipped, row.Email)
			continue
		case err != nil:
			letterError(w, err)
			return
		}
		reserved, err := a.priorMailboxExists(ctx, tx, row.Email)
		if err != nil {
			letterError(w, err)
			return
		}
		if reserved {
			fail(w, 409, "地址有历史数据，需从服务器恢复："+row.Email)
			return
		}
		if err := a.insertManagedAccount(ctx, tx, row.Email, hashes[i], row.Quota); err != nil {
			letterError(w, err)
			return
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO admin_account_actions(actor,target,action,affected,stamp)
			VALUES(?,?,?,?,?)`, actor, row.Email, "account_import", 0, time.Now().Unix()); err != nil {
			letterError(w, err)
			return
		}
		result.Created++
		result.Emails = append(result.Emails, row.Email)
	}
	if err := a.commitMailbox(tx, actor); err != nil {
		letterError(w, err)
		return
	}
	if len(result.Emails) == 0 {
		reply(w, http.StatusOK, result)
		return
	}
	reply(w, http.StatusCreated, result)
}

func (a *app) insertManagedAccount(ctx context.Context, tx *sql.Tx, email string, hash []byte, quota int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO managed_accounts(email,password_hash) VALUES(?,?)`, email, hash); err != nil {
		return err
	}
	// Reissued addresses must not match an old mail client's generation.
	if _, err := tx.ExecContext(ctx, `INSERT INTO account_access(owner,suspended,protocol_generation) VALUES(?,FALSE,?)`, email, 1+rand.Int64N(1<<62)); err != nil {
		return err
	}
	if err := a.seedMailboxLimits(ctx, tx, email); err != nil {
		return err
	}
	if quota > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE mailbox_quota SET limit_mib=? WHERE owner=?`, quota, email); err != nil {
			return err
		}
	}
	return nil
}
