"use strict";

function setupAdminOperators() {
  const form = adminElement("admin-operator-form");
  const addressInput = adminElement("admin-operator-address");
  const domainInput = adminElement("admin-operator-domain");
  const save = adminElement("admin-operator-save");
  const status = adminElement("admin-operator-status");
  const list = adminElement("admin-operator-list");
  const empty = adminElement("admin-operator-empty");
  const activePanel = adminElement("admin-operators-view");
  if (!form || !list) return () => {};

  function render(grants) {
    const rows = document.createDocumentFragment();
    for (const grant of grants) {
      const row = document.createElement("tr");
      row.insertCell().textContent = grant.address;
      row.insertCell().textContent = grant.domain;
      row.insertCell().textContent = grant.source === "config" ? "环境变量" : "后台" + (grant.createdBy ? "（" + grant.createdBy + "）" : "");
      const cell = row.insertCell();
      if (grant.source === "ui") {
        const remove = document.createElement("button");
        remove.type = "button";
        remove.className = "secondary";
        remove.textContent = "移除";
        remove.setAttribute("aria-label", "移除 " + grant.address + " 对 " + grant.domain + " 的管理权限");
        remove.addEventListener("click", async () => {
          if (!(await adminFeedback("移除 " + grant.address + " 对 " + grant.domain + " 的管理权限？", "confirm", "移除"))) return;
          try {
            await adminMailRequest("domain-admins/" + encodeURIComponent(grant.address) + "/" + encodeURIComponent(grant.domain), { method: "DELETE" });
            void adminFeedback("授权已移除。");
            await load();
          } catch (error) {
            void adminFeedback(error.message, "error");
          }
        });
        cell.append(remove);
      } else {
        cell.textContent = "由 HARBOR_DOMAIN_ADMINS 固定";
      }
      cell.className = "admin-domain-actions";
      rows.append(row);
    }
    list.replaceChildren(rows);
    empty.hidden = grants.length > 0;
  }

  async function load() {
    try {
      status.textContent = "正在读取域名管理员…";
      const payload = await adminMailRequest("domain-admins");
      render(payload.grants || []);
      status.textContent = "";
    } catch (error) {
      status.textContent = error.message;
    }
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (save.disabled) return;
    save.disabled = true;
    try {
      await adminMailRequest("domain-admins", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ address: addressInput.value.trim(), domain: domainInput.value.trim() }),
      });
      void adminFeedback("授权已保存。");
      form.reset();
      await load();
    } catch (error) {
      void adminFeedback(error.message, "error");
    } finally {
      save.disabled = false;
    }
  });

  return () => {
    activePanel.hidden = false;
    void load();
  };
}
