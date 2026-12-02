(function () {
  "use strict";

  function setupAdminBackups() {
    const activePanel = document.getElementById("admin-backups-view");
    const state = document.getElementById("admin-backup-state");
    const fileCell = document.getElementById("admin-backup-file");
    const lastCell = document.getElementById("admin-backup-last");
    const directoryCell = document.getElementById("admin-backup-directory");
    const note = document.getElementById("admin-backup-note");
    const items = document.getElementById("admin-backup-list");
    const empty = document.getElementById("admin-backup-empty");

    function sizeText(bytes) {
      if (!bytes) return "0 B";
      const units = ["B", "KiB", "MiB", "GiB"];
      let value = bytes;
      let unit = 0;
      while (value >= 1024 && unit < units.length - 1) {
        value /= 1024;
        unit += 1;
      }
      return `${unit === 0 ? value : value.toFixed(1)} ${units[unit]}`;
    }

    function render(report) {
      state.textContent = report.configured
        ? report.stale
          ? "最近一次成功已超过 26 小时"
          : "备份正常"
        : "未接入备份状态";
      state.dataset.kind = report.configured ? (report.stale ? "warning" : "ok") : "warning";
      fileCell.textContent = report.statusFile || "未设置 HARBOR_BACKUP_STATUS_FILE";
      lastCell.textContent = report.lastSuccess
        ? `${queueTime(report.lastSuccess)}（${report.stale ? "已过期" : "26 小时内"}）`
        : "—";
      directoryCell.textContent = report.directory
        ? `${report.directory}（共 ${sizeText(report.totalBytes)}）`
        : "未配置 HARBOR_BACKUP_DIR";
      note.hidden = !report.note;
      note.textContent = report.note || "";

      const rows = report.entries || [];
      items.replaceChildren(
        ...rows.map((entry) =>
          deliveryRow([
            entry.name,
            sizeText(entry.size),
            queueTime(entry.modified),
          ]),
        ),
      );
      empty.hidden = rows.length !== 0;
    }

    return async () => {
      activePanel.hidden = false;
      try {
        render(await adminMailRequest("backups"));
      } catch (error) {
        state.textContent = error.message;
        state.dataset.kind = "error";
      }
    };
  }

  window.setupAdminBackups = setupAdminBackups;
})();
