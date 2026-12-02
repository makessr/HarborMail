package server

import (
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	backupEntryLimit = 100
	backupStaleAfter = 26 * time.Hour
)

// backupEntry describes one artefact found in the optional local backup
// directory. Snapshot storage itself stays with the operator.
type backupEntry struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"`
	Kind     string `json:"kind"`
}

// backupReport summarises the operator-provided backup signals. It never
// reports a success it cannot read from disk.
type backupReport struct {
	Configured  bool          `json:"configured"`
	StatusFile  string        `json:"statusFile"`
	LastSuccess int64         `json:"lastSuccess"`
	Stale       bool          `json:"stale"`
	CheckedAt   int64         `json:"checkedAt"`
	Directory   string        `json:"directory"`
	Entries     []backupEntry `json:"entries"`
	TotalBytes  int64         `json:"totalBytes"`
	Note        string        `json:"note"`
}

func (a *app) backupReport() backupReport {
	report := backupReport{Entries: []backupEntry{}, CheckedAt: time.Now().Unix()}
	statusPath := strings.TrimSpace(os.Getenv("HARBOR_BACKUP_STATUS_FILE"))
	if statusPath == "" {
		report.Note = "未设置 HARBOR_BACKUP_STATUS_FILE，无法读取备份成功时间。请按运维文档让备份任务写入该文件。"
	} else {
		report.StatusFile = statusPath
		if stamp, err := readDeploymentBackup(statusPath); err == nil {
			report.Configured = true
			report.LastSuccess = stamp
			report.Stale = time.Since(time.Unix(stamp, 0)) > backupStaleAfter
		} else {
			report.Note = "备份状态文件无法读取或格式不正确，应包含 harbor_backup_last_success_timestamp_seconds。"
		}
	}

	directory := strings.TrimSpace(os.Getenv("HARBOR_BACKUP_DIR"))
	if directory == "" {
		return report
	}
	report.Directory = directory
	if !filepath.IsAbs(directory) {
		report.Note = joinNote(report.Note, "HARBOR_BACKUP_DIR 必须是绝对路径。")
		return report
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		report.Note = joinNote(report.Note, "无法读取备份目录，请检查挂载和权限。")
		return report
	}
	for _, entry := range entries {
		if len(report.Entries) >= backupEntryLimit {
			break
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		kind := "file"
		if strings.HasSuffix(name, ".gz") {
			kind = "archive"
		}
		report.Entries = append(report.Entries, backupEntry{
			Name: name, Size: info.Size(), Modified: info.ModTime().Unix(), Kind: kind,
		})
		report.TotalBytes += info.Size()
	}
	sort.Slice(report.Entries, func(i, j int) bool {
		return report.Entries[i].Modified > report.Entries[j].Modified
	})
	return report
}

func joinNote(existing, addition string) string {
	if existing == "" {
		return addition
	}
	return existing + " " + addition
}

func (a *app) adminBackups(w http.ResponseWriter, r *http.Request, _ string) {
	reply(w, http.StatusOK, a.backupReport())
}
