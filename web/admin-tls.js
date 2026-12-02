"use strict";

const tlsModeLabels = {
  "acme-http": "自动证书（HTTP-01）",
  "acme-dns": "自动证书（Cloudflare DNS-01）",
  pem: "手动证书文件",
  off: "未启用 TLS",
};

function setupAdminTLS() {
  const modeOutput = adminElement("admin-tls-mode");
  const summaryOutput = adminElement("admin-tls-summary");
  const itemsOutput = adminElement("admin-tls-items");
  const countOutput = adminElement("admin-tls-count");
  const emptyOutput = adminElement("admin-tls-empty");
  const issuesOutput = adminElement("admin-tls-issues");

  const button = document.createElement("button");
  button.type = "button";
  button.className = "secondary";
  button.textContent = "刷新";
  button.addEventListener("click", () => void load());
  modeOutput.before(button);
  const status = document.createElement("p");
  status.setAttribute("role", "status");
  summaryOutput.after(status);

  function render(statusReport) {
    modeOutput.textContent = tlsModeLabels[statusReport.mode] || statusReport.mode;
    const certificates = statusReport.certificates || [];
    const rows = [
      ["主机", statusReport.hosts?.length ? statusReport.hosts.join("、") : "—"],
      ["签发方式", statusReport.mode === "off" ? "—" : statusReport.challenge === "cloudflare" ? "DNS-01" : "HTTP-01"],
      ["目录地址", statusReport.directory || "默认 Let's Encrypt"],
      ["联系邮箱", statusReport.email || "—"],
      ["证书缓存", statusReport.cache || "—"],
    ];
    summaryOutput.replaceChildren(...rows.map(([term, value]) => {
      const dt = document.createElement("dt");
      dt.textContent = term;
      const dd = document.createElement("dd");
      dd.textContent = value;
      return [dt, dd];
    }).flat());
    itemsOutput.replaceChildren(...certificates.map(cert => {
      const row = document.createElement("tr");
      for (const value of [
        cert.host, cert.issuer, queueTime(cert.notBefore), queueTime(cert.notAfter),
        String(cert.daysLeft), cert.source === "cache" ? "本地缓存" : "证书文件",
      ]) {
        const cell = document.createElement("td");
        cell.textContent = value;
        row.append(cell);
      }
      return row;
    }));
    countOutput.textContent = certificates.length ? `共 ${certificates.length} 张` : "";
    emptyOutput.hidden = certificates.length > 0;
    issuesOutput.replaceChildren(...(statusReport.issues || []).map(issue => {
      const item = document.createElement("li");
      item.textContent = issue;
      return item;
    }));
    issuesOutput.hidden = !(statusReport.issues?.length);
  }

  async function load() {
    status.textContent = "";
    try {
      render(await adminMailRequest("tls"));
    } catch (error) {
      status.textContent = error.message;
    }
  }

  return () => {
    activePanel.hidden = false;
    void load();
  };
}
