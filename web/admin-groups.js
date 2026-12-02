"use strict";

function setupAdminGroups() {
  const form = adminElement("admin-group-form");
  const addressInput = adminElement("admin-group-address");
  const membersInput = adminElement("admin-group-members");
  const save = adminElement("admin-group-save");
  const status = adminElement("admin-group-status");
  const list = adminElement("admin-group-list");
  const empty = adminElement("admin-group-empty");
  const activePanel = adminElement("admin-groups-view");
  if (!form || !list) return () => {};

  function render(groups) {
    const rows = document.createDocumentFragment();
    for (const group of groups) {
      const row = document.createElement("tr");
      row.insertCell().textContent = group.address;
      row.insertCell().textContent = group.members.join("、");
      const cell = row.insertCell();
      const edit = document.createElement("button");
      edit.type = "button";
      edit.className = "secondary";
      edit.textContent = "编辑";
      edit.setAttribute("aria-label", "编辑 " + group.address);
      edit.addEventListener("click", () => {
        addressInput.value = group.address;
        membersInput.value = group.members.join("\n");
        addressInput.focus();
      });
      const remove = document.createElement("button");
      remove.type = "button";
      remove.className = "secondary";
      remove.textContent = "删除";
      remove.setAttribute("aria-label", "删除 " + group.address);
      remove.addEventListener("click", async () => {
        if (!(await adminFeedback("删除邮件组 " + group.address + "？成员邮箱不会受影响。", "confirm", "删除"))) return;
        try {
          await adminMailRequest("mail-groups/" + encodeURIComponent(group.address), { method: "DELETE" });
          void adminFeedback("邮件组已删除。");
          await load();
        } catch (error) {
          void adminFeedback(error.message, "error");
        }
      });
      cell.className = "admin-domain-actions";
      cell.append(edit, remove);
      rows.append(row);
    }
    list.replaceChildren(rows);
    empty.hidden = groups.length > 0;
  }

  async function load() {
    try {
      status.textContent = "正在读取邮件组…";
      render(await adminMailRequest("mail-groups"));
      status.textContent = "";
    } catch (error) {
      status.textContent = error.message;
    }
  }

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (save.disabled) return;
    const members = membersInput.value.split(/[\s,;]+/).map((item) => item.trim()).filter(Boolean);
    if (members.length === 0) {
      void adminFeedback("请至少填写一个成员邮箱。", "error");
      return;
    }
    save.disabled = true;
    try {
      await adminMailRequest("mail-groups", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ address: addressInput.value.trim(), members }),
      });
      void adminFeedback("邮件组已保存。");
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
