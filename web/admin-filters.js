"use strict";

function setupAdminFilters() {
  const form = adminElement("admin-inbound-rule-form");
  const submit = form.querySelector('[type="submit"]');
  const status = adminElement("admin-inbound-rule-status");
  const items = adminElement("admin-inbound-rule-items");
  const empty = adminElement("admin-inbound-rule-empty");
  const count = adminElement("admin-inbound-rule-count");
  const typeLabels = { address: "发件地址", domain: "发件域名", ip: "来源 IP" };
  const actionLabels = { block: "拦截", allow: "放行" };

  async function load() {
    refresh.disabled = true;
    try {
      const response = await fetch("/api/admin/inbound-rules");
      if (response.status === 401 || response.status === 403) return location.replace("/");
      if (!response.ok) throw new Error();
      const data = await response.json();
      items.replaceChildren(...data.rules.map(rule => {
        const remove = document.createElement("button");
        remove.type = "button";
        remove.className = "secondary";
        remove.textContent = "删除";
        remove.addEventListener("click", async () => {
          if (!await adminFeedback("删除 " + rule.pattern + " 的规则？", "confirm", "删除")) return;
          const result = await fetch("/api/admin/inbound-rules/" + rule.id, { method: "DELETE" });
          if (!result.ok) return void adminFeedback("无法删除规则。", "error");
          await load();
          void adminFeedback("已删除规则。");
        });
        return deliveryRow([
          typeLabels[rule.patternType] || rule.patternType,
          rule.pattern,
          actionLabels[rule.action] || rule.action,
          rule.note || "—",
          queueTime(rule.createdAt),
          remove
        ]);
      }));
      count.textContent = data.rules.length ? "共 " + data.rules.length + " 条" : "";
      empty.hidden = data.rules.length !== 0;
      activePanel.hidden = false;
      statusOutput.textContent = "";
    } catch {
      statusOutput.textContent = "无法读取过滤规则";
    } finally {
      refresh.disabled = false;
    }
  }

  form.addEventListener("submit", async event => {
    event.preventDefault();
    if (submit.disabled) return;
    submit.disabled = true;
    status.textContent = "正在保存…";
    try {
      const body = {
        patternType: form.elements.patternType.value,
        pattern: form.elements.pattern.value,
        action: form.elements.action.value,
        note: form.elements.note.value
      };
      const response = await fetch("/api/admin/inbound-rules", {
        method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body)
      });
      const data = await response.json().catch(() => ({}));
      if (!response.ok) throw new Error(data.error || "无法保存规则。");
      form.elements.pattern.value = "";
      form.elements.note.value = "";
      status.textContent = "已保存。";
      await load();
    } catch (error) {
      status.textContent = error.message || "无法保存规则。";
    } finally {
      submit.disabled = false;
    }
  });

  return () => load();
}
