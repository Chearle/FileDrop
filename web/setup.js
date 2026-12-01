"use strict";

const form = document.querySelector("#setup-form");
const hostFields = document.querySelector("#host-fields");
const signalFields = document.querySelector("#signal-fields");
const enableTurn = document.querySelector("#enable-turn");
const turnFields = document.querySelector("#turn-fields");
const submit = document.querySelector("#setup-submit");
const errorText = document.querySelector("#setup-error");
const storageDir = document.querySelector("#storage-dir");
const pickFolder = document.querySelector("#pick-folder");
const resetAuth = document.querySelector("#reset-auth");

function selectedRole() {
  return form.querySelector('input[name="role"]:checked').value;
}

function updateRole() {
  const isHost = selectedRole() === "host";
  hostFields.hidden = !isHost;
  signalFields.hidden = isHost;
}

function updateTurn() {
  turnFields.hidden = !enableTurn.checked;
}

form.querySelectorAll('input[name="role"]').forEach(input => input.addEventListener("change", updateRole));
enableTurn.addEventListener("change", updateTurn);

pickFolder.addEventListener("click", async () => {
  pickFolder.disabled = true;
  pickFolder.textContent = "请选择…";
  try {
    const response = await fetch("/api/setup/pick-folder", { method: "POST" });
    const payload = await response.json();
    if (!response.ok) throw new Error(payload.error || "无法选择文件夹");
    if (payload.path) storageDir.value = payload.path;
  } catch (error) {
    errorText.textContent = error.message;
  } finally {
    pickFolder.disabled = false;
    pickFolder.textContent = "选择文件夹";
  }
});

form.addEventListener("submit", async event => {
  event.preventDefault();
  errorText.textContent = "";
  const password = document.querySelector("#setup-password").value;
  const confirm = document.querySelector("#setup-confirm").value;
  const connectPassword = document.querySelector("#connect-password").value;
  const connectConfirm = document.querySelector("#connect-confirm").value;
  if (password.length < 8) {
    errorText.textContent = "访问密码至少需要 8 位";
    return;
  }
  if (password !== confirm) {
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
updateTurn();
