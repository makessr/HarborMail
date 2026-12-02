// Bulk account import for the accounts page. The export column stays a plain
// link so the browser handles the CSV download.
function setupAdminAccountsImport() {
  const form = document.getElementById("admin-accounts-import-form");
  const csv = document.getElementById("admin-accounts-import-csv");
  const password = document.getElementById("admin-accounts-import-password");
  const status = document.getElementById("admin-accounts-import-status");
  const button = form?.querySelector("button[type=submit]");
  if (!form || !csv || !password || !status || !button) return () => {};
  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (button.disabled) return;
    button.disabled = true;
    status.textContent = "正在导入…";
    try {
      const response = await fetch("/api/admin/accounts/import", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ csv: csv.value, password: password.value }),
      });
      if (response.status === 401) {
        location.replace("/");
        return;
      }
      const result = await response.json();
      if (!response.ok) {
        status.textContent = result.error || "导入失败，请检查内容后重试。";
        return;
      }
      const skipped = result.skipped?.length ? "，跳过 " + result.skipped.join("、") : "";
      status.textContent = "已创建 " + result.created + " 个账号" + skipped + "。";
      password.value = "";
      if (result.created) {
        csv.value = "";
        void adminFeedback("已创建 " + result.created + " 个账号。");
        if (typeof loadOverview === "function") await loadOverview();
      }
    } catch {
      status.textContent = "未收到导入结果，请刷新账号列表核对。";
    } finally {
      button.disabled = false;
    }
  });
  return () => {};
}
