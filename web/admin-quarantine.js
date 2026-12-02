"use strict";

function setupAdminQuarantine() {
  const items = adminElement("admin-quarantine-items");
  const more = adminElement("admin-quarantine-more");
  const dialog = adminElement("admin-quarantine-dialog");
  const form = adminElement("admin-quarantine-form");
  const submit = form.querySelector('[type="submit"]');
  const expire = adminElement("admin-quarantine-expire");
  const retention = adminElement("admin-quarantine-retention");
  let before = 0;
  let pending;

  async function load(cursor = 0) {
    more.disabled = refresh.disabled = true;
    try {
      const response = await fetch("/api/admin/quarantine?before=" + cursor);
      if (response.status === 401 || response.status === 403) return location.replace("/");
      if (!response.ok) throw new Error();
      const data = await response.json();
      adminElement("admin-identity").textContent = data.email;
      items.replaceChildren(...data.items.map(item => {
        const actions = document.createElement("div");
        actions.className = "admin-row-actions";
        for (const [action, label, title] of [
          ["discard", "删除", "永久删除隔离邮件"],
          ["release", "释放", "确认误报并释放到原收件人的垃圾邮件"]
        ]) {
          const button = document.createElement("button");
          button.type = "button";
          button.className = "secondary";
          button.textContent = label;
          button.addEventListener("click", () => {
            pending = { id: item.id, action };
            form.reset();
            adminElement("admin-quarantine-action").textContent = title;
            dialog.showModal();
          });
          actions.append(button);
        }
        return deliveryRow([new Date(item.stamp * 1000).toLocaleString(), item.sender || "空信封发件人",
          item.recipients.map(entry => entry.Address).join("、"), Math.ceil(item.size / 1024) + " KiB", actions]);
      }));
      before = data.items.at(-1)?.id || 0;
      more.hidden = data.items.length < 100;
      activePanel.hidden = false;
      adminElement("admin-quarantine-empty").hidden = data.items.length !== 0;
      retention.textContent = data.retentionDays
        ? "保留 " + data.retentionDays + " 天，超期由服务端每小时清理"
        : "自动清理已关闭，隔离邮件会一直保留";
      statusOutput.textContent = "";
    } catch {
      statusOutput.textContent = "无法读取隔离邮件";
    } finally {
      more.disabled = refresh.disabled = false;
    }
  }

  more.addEventListener("click", () => load(before));
  expire.addEventListener("click", async () => {
    if (expire.disabled) return;
    expire.disabled = true;
    try {
      const response = await fetch("/api/admin/quarantine/expire", {
        method: "POST", headers: { "Content-Type": "application/json" }, body: "{}"
      });
      if (response.status === 401 || response.status === 403) return location.replace("/");
      const result = await response.json();
      if (!response.ok) throw new Error(result.error);
      await load();
      void adminFeedback(result.deleted ? "已清理 " + result.deleted + " 封过期隔离邮件。" : "没有需要清理的隔离邮件。");
    } catch (error) {
      void adminFeedback(error.message || "无法清理隔离邮件。", "error");
    } finally {
      expire.disabled = false;
    }
  });
  adminElement("admin-quarantine-cancel").addEventListener("click", () => { if (!submit.disabled) dialog.close(); });
  dialog.addEventListener("cancel", event => { if (submit.disabled) event.preventDefault(); });
  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (!pending || submit.disabled) return;
    const password = form.elements.password.value;
    form.elements.password.value = "";
    submit.disabled = true;
    try {
      const response = await fetch("/api/admin/quarantine/" + pending.id, {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action: pending.action, password })
      });
      if (!response.ok) throw new Error((await response.json()).error);
      dialog.close();
      await load();
      void adminFeedback("已处理隔离邮件。");
    } catch (error) {
      void adminFeedback(error.message || "无法处置隔离邮件。", "error");
    } finally {
      submit.disabled = false;
    }
  });
  return () => load();
}
