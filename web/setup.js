"use strict";

const form = document.querySelector("#setup-form");
const hostFields = document.querySelector("#host-fields");
const signalFields = document.querySelector("#signal-fields");
const enableTurn = document.querySelector("#enable-turn");
const submit = document.querySelector("#setup-submit");
const errorText = document.querySelector("#setup-error");
const storageDir = document.querySelector("#storage-dir");
const pickFolder = document.querySelector("#pick-folder");
const resetAuth = document.querySelector("#reset-auth");
const accessPasswordFields = document.querySelector("#access-password-fields");
const accessPasswordConfirmFields = document.querySelector("#access-password-confirm-fields");
const folderDialog = document.querySelector("#folder-dialog");
const folderPath = document.querySelector("#folder-path");
const folderList = document.querySelector("#folder-list");
const folderUp = document.querySelector("#folder-up");
const folderNew = document.querySelector("#folder-new");
const folderSelect = document.querySelector("#folder-select");
const folderError = document.querySelector("#folder-error");
let currentFolder = "";

async function keepSetupAlive() {
  try {
    await fetch("/api/setup/heartbeat", { method: "POST", cache: "no-store" });
  } catch {
    // The setup process may already have exited.
  }
}

keepSetupAlive();
setInterval(keepSetupAlive, 5000);
window.addEventListener("pagehide", () => {
  navigator.sendBeacon("/api/setup/abandon");
});

function selectedRole() {
  return form.querySelector('input[name="role"]:checked').value;
}

function updateRole() {
  const isHost = selectedRole() === "host";
  hostFields.hidden = !isHost;
  signalFields.hidden = isHost;
  accessPasswordFields.hidden = isHost;
  accessPasswordConfirmFields.hidden = isHost;
  document.querySelector("#access-password-label").textContent = isHost ? "A 本地管理密码" : "C 登录密码";
}

form.querySelectorAll('input[name="role"]').forEach(input => input.addEventListener("change", updateRole));

async function browseFolders(path) {
  folderError.textContent = "";
  try {
    const response = await fetch(`/api/setup/browse?path=${encodeURIComponent(path)}`);
    const payload = await response.json();
    if (!response.ok) throw new Error(payload.error || "无法读取文件夹");
    currentFolder = payload.path || "";
    folderPath.textContent = currentFolder || "此电脑";
    folderUp.disabled = !currentFolder && !payload.parent;
    folderSelect.disabled = !currentFolder;
    folderList.replaceChildren();
    if (!payload.entries.length) {
      folderList.innerHTML = '<div class="folder-empty">此文件夹中没有子文件夹</div>';
      return;
    }
    for (const entry of payload.entries) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "folder-entry";
      const icon = document.createElement("span");
      icon.textContent = "◆";
      const name = document.createElement("span");
      name.textContent = entry.name;
      button.append(icon, name);
      button.addEventListener("click", () => browseFolders(entry.path));
      folderList.append(button);
    }
    folderList.dataset.parent = payload.parent || "";
  } catch (error) {
    folderError.textContent = error.message;
  }
}

pickFolder.addEventListener("click", () => {
  folderDialog.showModal();
  browseFolders(storageDir.value.trim());
});
folderUp.addEventListener("click", () => browseFolders(folderList.dataset.parent || ""));
document.querySelector("#folder-close").addEventListener("click", () => folderDialog.close());
document.querySelector("#folder-cancel").addEventListener("click", () => folderDialog.close());
folderSelect.addEventListener("click", () => {
  if (!currentFolder) return;
  storageDir.value = currentFolder;
  folderDialog.close();
});
folderNew.addEventListener("click", async () => {
  if (!currentFolder) {
    folderError.textContent = "请先进入要创建子文件夹的目录";
    return;
  }
  const name = window.prompt("请输入新文件夹名称");
  if (!name) return;
  try {
    const response = await fetch("/api/setup/mkdir", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ path: currentFolder, name })
    });
    const payload = await response.json();
    if (!response.ok) throw new Error(payload.error || "创建失败");
    await browseFolders(payload.path);
  } catch (error) {
    folderError.textContent = error.message;
  }
});

form.addEventListener("submit", async event => {
  event.preventDefault();
  errorText.textContent = "";
  const password = document.querySelector("#setup-password").value;
  const confirm = document.querySelector("#setup-confirm").value;
  const connectPassword = document.querySelector("#connect-password").value;
  const connectConfirm = document.querySelector("#connect-confirm").value;
  if (selectedRole() === "signal" && password.length < 8) {
    errorText.textContent = "访问密码至少需要 8 位";
    return;
  }
  if (selectedRole() === "signal" && password !== confirm) {
    errorText.textContent = "两次输入的密码不一致";
    return;
  }
  if (selectedRole() === "host" && connectPassword.length < 8) {
    errorText.textContent = "A 主机连接密码至少需要 8 位";
    return;
  }
  if (selectedRole() === "host" && connectPassword !== connectConfirm) {
    errorText.textContent = "两次输入的 A 主机连接密码不一致";
    return;
  }
  submit.disabled = true;
  submit.textContent = "正在保存并启动…";
  try {
    const response = await fetch("/api/setup", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        role: selectedRole(),
        password,
        signalUrl: document.querySelector("#signal-url").value,
        hostAccessKey: document.querySelector("#host-access-key").value,
        publicIp: document.querySelector("#public-ip").value,
        enableTurn: enableTurn.checked,
        storageDir: storageDir.value,
        hostName: document.querySelector("#host-name").value,
        connectPassword
      })
    });
    const payload = await response.json();
    if (!response.ok) {
      if (payload.code === "auth_exists") {
        resetAuth.hidden = false;
        errorText.textContent = `${payload.error}\n旧密码文件：${payload.authPath}`;
        errorText.style.whiteSpace = "pre-line";
        throw { handled: true };
      }
      throw new Error(payload.error || "配置失败");
    }
    document.querySelector(".setup-card").innerHTML = `
      <div class="setup-success">
        <div class="success-check">✓</div>
        <h1>配置完成</h1>
        <p>${payload.message}</p>
        <p>现在可以关闭此页面。以后双击 FileDrop.exe 即可打开托盘程序。</p>
      </div>
    `;
  } catch (error) {
    if (!error.handled) errorText.textContent = error.message;
    submit.disabled = false;
    submit.textContent = "完成配置并启动";
  }
});

resetAuth.addEventListener("click", async () => {
  resetAuth.disabled = true;
  resetAuth.textContent = "正在清除…";
  try {
    const response = await fetch("/api/setup/reset-auth", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        role: selectedRole(),
        storageDir: storageDir.value
      })
    });
    const payload = await response.json();
    if (!response.ok) throw new Error(payload.error || "清除失败");
    resetAuth.hidden = true;
    errorText.textContent = payload.message;
  } catch (error) {
    errorText.textContent = error.message;
  } finally {
    resetAuth.disabled = false;
    resetAuth.textContent = "清除旧密码并重新设置";
  }
});

updateRole();
