"use strict";

let logPoll = null;

function setupAdminLogs() {
  const output = adminElement("admin-logs-output");
  const level = adminElement("admin-logs-level");
  const refresh = adminElement("admin-logs-refresh");
  const status = adminElement("admin-logs-status");
  const store = adminElement("admin-logs-store");
  const panel = adminElement("admin-logs-view");
  let lastSeq = 0;

  function describeStore(path) {
    if (!store) return;
    store.textContent = path
      ? "日志同时写入 " + path + "，单个文件满 10 MiB 轮转，保留 3 份历史。"
      : "日志只保存在内存里，重启后清空；设置 HARBOR_LOG_FILE 可写入文件并在重启后继续显示最近的历史。";
  }

  async function load(reset) {
    if (reset) {
      output.textContent = "";
      lastSeq = 0;
    }
    try {
      const response = await fetch("/api/admin/logs?after=" + lastSeq + "&level=" + level.value);
      if (response.status === 401 || response.status === 403) return location.replace("/");
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (data.entries.length) {
        const lines = data.entries.map(entry => {
          const time = new Date(entry.stamp * 1000).toLocaleTimeString();
          return time + "  " + entry.line;
        });
        output.textContent = output.textContent
          ? output.textContent + "\n" + lines.join("\n")
          : lines.join("\n");
        lastSeq = data.entries.at(-1).seq;
        const atBottom = output.scrollHeight - output.scrollTop - output.clientHeight < 48;
        if (atBottom) output.scrollTop = output.scrollHeight;
      }
      status.textContent = data.entries.length ? "已更新到最新一行" : "没有新的日志";
      describeStore(data.file);
      activePanel.hidden = false;
      panel.hidden = false;
    } catch {
      status.textContent = "无法读取日志";
    }
  }

  refresh.addEventListener("click", () => load(false));
  level.addEventListener("change", () => load(true));
  return () => {
    activePanel.hidden = false;
    panel.hidden = false;
    void load(true);
    clearInterval(logPoll);
    logPoll = setInterval(() => {
      if (panel.hidden || document.visibilityState === "hidden") return;
      void load(false);
    }, 15000);
  };
}
