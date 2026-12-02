const autoReplyDialog = byId("auto-reply-dialog");
const autoReplyForm = byId("auto-reply-form");
const autoReplyEnabled = byId("auto-reply-enabled");
const autoReplySubject = byId("auto-reply-subject");
const autoReplyBody = byId("auto-reply-body");
const autoReplyStart = byId("auto-reply-start");
const autoReplyEnd = byId("auto-reply-end");
const autoReplyError = byId("auto-reply-error");

function localDateTime(timestamp) {
  if (!timestamp) return "";
  const date = new Date(timestamp * 1000);
  const pad = value => String(value).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function autoReplySeconds(input) {
  if (!input.value) return 0;
  const parsed = new Date(input.value);
  return Number.isNaN(parsed.getTime()) ? 0 : Math.floor(parsed.getTime() / 1000);
}

function displayAutoReply(settings) {
  autoReplyEnabled.checked = Boolean(settings.enabled);
  autoReplySubject.value = settings.subject || "";
  autoReplyBody.value = settings.body || "";
  autoReplyStart.value = localDateTime(settings.startAt);
  autoReplyEnd.value = localDateTime(settings.endAt);
  autoReplyError.textContent = "";
}

byId("show-auto-reply").addEventListener("click", async () => {
  try {
    displayAutoReply(await api("auto-reply"));
    autoReplyDialog.showModal();
  } catch (failure) {
    toast(failure.message);
  }
});

byId("close-auto-reply").addEventListener("click", () => autoReplyDialog.close());
byId("auto-reply-cancel").addEventListener("click", () => autoReplyDialog.close());

autoReplyForm.addEventListener("submit", async event => {
  event.preventDefault();
  const controls = autoReplyForm.querySelectorAll("button, input, textarea");
  controls.forEach(control => { control.disabled = true; });
  autoReplyError.textContent = "";
  try {
    const saved = await api("auto-reply", "PUT", {
      enabled: autoReplyEnabled.checked,
      subject: autoReplySubject.value.trim(),
      body: autoReplyBody.value.trim(),
      startAt: autoReplySeconds(autoReplyStart),
      endAt: autoReplySeconds(autoReplyEnd),
    });
    displayAutoReply(saved);
    autoReplyDialog.close();
    toast(saved.enabled ? "自动回复已开启" : "自动回复已关闭");
  } catch (failure) {
    autoReplyError.textContent = failure.message;
  } finally {
    controls.forEach(control => { control.disabled = false; });
  }
});
