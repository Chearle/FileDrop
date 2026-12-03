"use strict";

const FALLBACK_ICE_SERVERS = [
  { urls: "stun:stun.cloudflare.com:3478" },
  { urls: "stun:stun.l.google.com:19302" }
];

class CancelledUploadError extends Error {
  constructor() {
    super("上传已取消");
    this.name = "CancelledUploadError";
  }
}

const state = {
  info: { maxUpload: 1024 ** 4, maxParallel: 6 },
  room: new URLSearchParams(location.search).get("room") || "",
  pc: null,
  control: null,
  uploadLanes: [],
  downloadChannel: null,
  connected: false,
  authenticated: false,
  connecting: false,
  hosts: [],
  selectedHost: null,
  connectPassword: "",
  files: [],
  tasks: [],
  activeTask: 0,
  requestSeq: 0,
  pending: new Map(),
  ackWaiters: new Map(),
  clientId: "",
  download: null,
  redirecting: false,
  restoreAttempted: false
};

function newID() {
  if (globalThis.crypto?.randomUUID) return crypto.randomUUID();
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}-${Math.random().toString(36).slice(2)}`;
}

state.clientId = newID();

const el = {
  connection: document.querySelector("#connection"),
  connectionText: document.querySelector("#connection-text"),
  connectCard: document.querySelector("#connection-card"),
  connectTitle: document.querySelector("#connect-title"),
  connectDetail: document.querySelector("#connect-detail"),
  connectButton: document.querySelector("#connect-button"),
  hostState: document.querySelector("#host-state"),
  roomCode: document.querySelector("#room-code"),
  uploadLimit: document.querySelector("#upload-limit"),
  dropzone: document.querySelector("#dropzone"),
  fileInput: document.querySelector("#file-input"),
  queue: document.querySelector("#queue"),
  fileList: document.querySelector("#file-list"),
  fileCount: document.querySelector("#file-count"),
  totalSize: document.querySelector("#total-size"),
  downloadQueue: document.querySelector("#download-queue"),
  refresh: document.querySelector("#refresh-files"),
  toast: document.querySelector("#toast-region"),
  dropOverlay: document.querySelector("#drop-overlay")
  ,
  hostList: document.querySelector("#host-list"),
  refreshHosts: document.querySelector("#refresh-hosts"),
  connectDialog: document.querySelector("#connect-dialog"),
  connectForm: document.querySelector("#connect-form"),
  connectHostName: document.querySelector("#connect-host-name"),
  hostPassword: document.querySelector("#host-password"),
  hostPasswordError: document.querySelector("#host-password-error"),
  cancelConnect: document.querySelector("#cancel-connect"),
  hostAccessPanel: document.querySelector("#host-access-panel"),
  hostAccessKey: document.querySelector("#host-access-key"),
  hostAccessLink: document.querySelector("#host-access-link"),
  hostLinkRow: document.querySelector("#host-link-row"),
  copyHostKey: document.querySelector("#copy-host-key"),
  copyHostLink: document.querySelector("#copy-host-link"),
  refreshHostKey: document.querySelector("#refresh-host-key"),
  logout: document.querySelector("#logout-button")
};

function formatBytes(value) {
  if (!Number.isFinite(value) || value <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const index = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const number = value / 1024 ** index;
  return `${number.toFixed(index === 0 || number >= 100 ? 0 : 1)} ${units[index]}`;
}

function formatRate(value) {
  return `${formatBytes(value)}/s`;
}

function formatDuration(seconds) {
  if (!Number.isFinite(seconds) || seconds <= 0) return "计算中";
  if (seconds < 60) return `${Math.ceil(seconds)} 秒`;
  const minutes = Math.floor(seconds / 60);
  const rest = Math.ceil(seconds % 60);
  if (minutes < 60) return `${minutes} 分 ${rest} 秒`;
  const hours = Math.floor(minutes / 60);
  return `${hours} 小时 ${minutes % 60} 分`;
}

function fileExtension(name) {
  const index = name.lastIndexOf(".");
  return index > 0 ? name.slice(index + 1, index + 5).toUpperCase() : "FILE";
}

function toast(message, type = "info") {
  const node = document.createElement("div");
  node.className = `toast ${type}`;
  node.textContent = message;
  el.toast.append(node);
  setTimeout(() => node.remove(), 4200);
}

function setConnection(mode, text, title, detail) {
  el.connection.classList.remove("online", "offline");
  if (mode) el.connection.classList.add(mode);
  el.connectionText.textContent = text;
  if (title) el.connectTitle.textContent = title;
  if (detail) el.connectDetail.textContent = detail;
  el.hostState.textContent = state.connected ? "A 主机 · 已连接" : text;
}

async function api(pathName, options = {}) {
  const headers = new Headers(options.headers || {});
  if (options.body && typeof options.body === "string") {
    headers.set("Content-Type", "application/json");
  }
  const response = await fetch(pathName, { ...options, headers, cache: "no-store" });
  if (response.status === 401) {
    state.redirecting = true;
    const next = `${location.pathname}${location.search}`;
    location.replace(`/login?next=${encodeURIComponent(next)}`);
    throw new Error("登录已过期");
  }
  const payload = (response.headers.get("content-type") || "").includes("application/json")
    ? await response.json()
    : null;
  if (!response.ok) throw new Error(payload?.error || `请求失败 (${response.status})`);
  return payload;
}

function applyHostAccess(info) {
  if (!info?.hostAccess) {
    el.hostAccessPanel.hidden = true;
    return;
  }
  el.hostAccessPanel.hidden = false;
  el.hostAccessKey.value = info.hostAccess.key || "";
  el.hostAccessLink.value = info.hostAccess.link || "";
  el.hostLinkRow.hidden = !el.hostAccessLink.value;
}

async function refreshHostAccess() {
  try {
    const info = await api("/api/info");
    applyHostAccess(info);
  } catch (error) {
    if (!state.redirecting) toast(error.message, "error");
  }
}

async function loadHosts(openRequestedRoom = false) {
  try {
    const payload = await api("/api/hosts");
    state.hosts = payload.hosts || [];
    renderHosts();
    setConnection("online", "C 已登录", "请选择要连接的 A 主机", "登录 C 后仍需输入 A 主机的独立连接密码。");
    if (!state.restoreAttempted) {
      state.restoreAttempted = true;
      const saved = loadSavedSession();
      const host = saved && state.hosts.find(item => item.roomId === saved.roomId);
      if (host && saved.connectPassword) {
        state.selectedHost = host;
        state.room = host.roomId;
        state.connectPassword = saved.connectPassword;
        el.roomCode.textContent = `${host.roomId.slice(0, 8)}…`;
        setConnection("", "恢复上次连接", "正在重新连接 A 主机", `正在恢复：${host.name || "A 主机"}`);
        connect();
        return;
      }
    }
    if (openRequestedRoom && state.room) {
      const requested = state.hosts.find(host => host.roomId === state.room);
      if (requested) openConnectDialog(requested);
      else setConnection("offline", "主机不在线", "找不到链接对应的主机", "请从在线主机列表重新选择。");
    }
  } catch (error) {
    if (state.redirecting) return;
    setConnection("offline", "读取失败", "无法读取在线主机", error.message);
    toast(error.message, "error");
  }
}

function renderHosts() {
  el.hostList.replaceChildren();
  if (!state.hosts.length) {
    el.hostList.innerHTML = '<div class="empty-state"><p>目前没有在线的 A 主机</p></div>';
    return;
  }
  const fragment = document.createDocumentFragment();
  for (const host of state.hosts) {
    const row = document.createElement("div");
    row.className = "host-row";
    const icon = document.createElement("span");
    icon.className = "host-online";
    icon.innerHTML = '<svg viewBox="0 0 24 24"><rect x="3.5" y="5" width="17" height="11" rx="2" fill="none" stroke="currentColor" stroke-width="1.6"/><path d="M9 20h6M12 16v4" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>';
    const copy = document.createElement("div");
    copy.className = "host-copy";
    const name = document.createElement("strong");
    name.textContent = host.name || "FileDrop 主机";
    const detail = document.createElement("small");
    detail.textContent = state.selectedHost?.roomId === host.roomId && state.connected
      ? "当前已连接"
      : `在线 · ${new Intl.DateTimeFormat("zh-CN", { hour: "2-digit", minute: "2-digit" }).format(new Date(host.onlineAt))}`;
    copy.append(name, detail);
    const button = document.createElement("button");
    button.className = "host-connect";
    button.type = "button";
    button.textContent = state.selectedHost?.roomId === host.roomId && state.connected ? "已连接" : "连接";
    button.disabled = state.selectedHost?.roomId === host.roomId && state.connected;
    button.addEventListener("click", () => openConnectDialog(host));
    row.append(icon, copy, button);
    fragment.append(row);
  }
  el.hostList.append(fragment);
}

function openConnectDialog(host) {
  if (state.pc && (!state.selectedHost || state.selectedHost.roomId !== host.roomId)) {
    disconnectPeer();
  }
  state.selectedHost = host;
  state.room = host.roomId;
  state.connectPassword = "";
  el.roomCode.textContent = `${host.roomId.slice(0, 8)}…`;
  el.connectHostName.textContent = host.name || "A 主机";
  el.hostPassword.value = "";
  el.hostPasswordError.textContent = "";
  el.connectDialog.showModal();
  setTimeout(() => el.hostPassword.focus(), 30);
}

function waitForICE(pc) {
  if (pc.iceGatheringState === "complete") return Promise.resolve();
  return new Promise(resolve => {
    const finish = () => {
      pc.removeEventListener("icegatheringstatechange", changed);
      resolve();
    };
    const changed = () => {
      if (pc.iceGatheringState === "complete") finish();
    };
    pc.addEventListener("icegatheringstatechange", changed);
    setTimeout(finish, 6000);
  });
}

function channelOpen(channel) {
  if (channel.readyState === "open") return Promise.resolve();
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error("P2P 数据通道超时")), 20000);
    channel.onopen = () => {
      clearTimeout(timeout);
      resolve();
    };
  });
}

async function connect() {
  if (!state.room) {
    setConnection("offline", "未选择主机", "请先选择 A 主机", "从在线主机列表点击“连接”。");
    return;
  }
  if (state.connecting) return;
  state.connecting = true;
  el.connectButton.disabled = true;
  setConnection("", "交换地址中", "正在建立 P2P 直连", "云端 C 只转发少量握手数据。");

  try {
    let signalStatus = null;
    for (let attempt = 0; attempt < 6; attempt++) {
      signalStatus = await api(`/api/signaling/status?room=${encodeURIComponent(state.room)}`);
      if (signalStatus.hostOnline) break;
      setConnection("", "等待 A 主机", "A 主机尚未上线", `正在等待信令心跳 (${attempt + 1}/6)…`);
      await new Promise(resolve => setTimeout(resolve, 800));
    }
    if (!signalStatus.hostOnline) {
      throw new Error("A 主机尚未在信令服务器上线，请确认 start-host.cmd 正在运行");
    }
    if (state.pc) state.pc.close();
    state.ackWaiters.clear();
    state.pending.clear();

    const ice = await api(`/api/ice?room=${encodeURIComponent(state.room)}`);
    const pc = new RTCPeerConnection({
      iceServers: ice.iceServers?.length ? ice.iceServers : FALLBACK_ICE_SERVERS
    });
    state.pc = pc;
    state.uploadLanes = Array.from({ length: state.info.maxParallel }, (_, index) => {
      const channel = pc.createDataChannel(`upload-${index}`, { ordered: true });
      channel.binaryType = "arraybuffer";
      channel.bufferedAmountLowThreshold = 512 * 1024;
      return channel;
    });
    const control = pc.createDataChannel("control", { ordered: true });
    state.control = control;
    state.downloadChannel = pc.createDataChannel("download-0", { ordered: true });
    state.downloadChannel.binaryType = "arraybuffer";
    state.downloadChannel.onmessage = event => receiveDownloadFrame(event.data);
    control.onmessage = event => handleControlMessage(event.data);

    pc.onconnectionstatechange = () => {
      if (pc !== state.pc) return;
      const status = pc.connectionState;
      if (status === "connected") {
        setConnection("", "验证连接密码", "P2P 通道已建立", "正在通过加密通道验证主机连接密码。");
      } else if (["failed", "disconnected", "closed"].includes(status)) {
        state.connected = false;
        state.authenticated = false;
        if (state.download && !state.download.finished) {
          abortDownload("P2P 连接中断，下载已取消");
        }
        setConnection("offline", "P2P 已断开", "连接已断开", "请点击重新连接。");
        el.dropzone.disabled = true;
      }
    };

    const offer = await pc.createOffer();
    await pc.setLocalDescription(offer);
    await waitForICE(pc);
    const local = pc.localDescription;
    await api(`/api/signaling/offer?room=${encodeURIComponent(state.room)}`, {
      method: "POST",
      body: JSON.stringify({
        id: state.clientId,
        sdp: local.sdp
      })
    });
    const answer = await api(
      `/api/signaling/answer?room=${encodeURIComponent(state.room)}&client=${encodeURIComponent(state.clientId)}`
    );
    await pc.setRemoteDescription({ type: "answer", sdp: answer.sdp });
    await Promise.all([control, ...state.uploadLanes, state.downloadChannel].map(channelOpen));
    await requestControl({ type: "auth", password: state.connectPassword });
    state.authenticated = true;
    state.connected = true;
    saveSession(state.selectedHost, state.connectPassword);
    state.connectPassword = "";
    setConnection("online", "P2P 已连接", "P2P 直连已建立", "连接密码验证通过，文件正文直接进入 A 主机。");
    el.dropzone.disabled = false;
    el.uploadLimit.textContent = `单文件上限 ${formatBytes(state.info.maxUpload)}`;
    renderHosts();
    requestFiles();
    processQueue();
  } catch (error) {
    console.error(error);
    state.connected = false;
    state.authenticated = false;
    if (state.pc) state.pc.close();
    setConnection("offline", "连接失败", "无法建立 P2P 直连", error.message);
    toast(error.message, "error");
    if (state.selectedHost) {
      el.hostPasswordError.textContent = error.message;
      el.connectDialog.showModal();
    }
  } finally {
    state.connecting = false;
    el.connectButton.disabled = false;
  }
}

function handleControlMessage(data) {
  let message;
  try {
    message = JSON.parse(data);
  } catch {
    return;
  }
  if (message.requestId && state.pending.has(message.requestId)) {
    const pending = state.pending.get(message.requestId);
    if (message.type === "error") {
      state.pending.delete(message.requestId);
      pending.reject(new Error(message.message || "A 主机返回错误"));
    } else if (message.type !== "download-start") {
      state.pending.delete(message.requestId);
      pending.resolve(message);
    }
  }
  if (message.type === "chunk-ack" && state.ackWaiters.has(message.index)) {
    state.ackWaiters.get(message.index).resolve();
    state.ackWaiters.delete(message.index);
  } else if (message.type === "chunk-error" && state.ackWaiters.has(message.index)) {
    state.ackWaiters.get(message.index).reject(new Error(message.message));
    state.ackWaiters.delete(message.index);
  } else if (message.type === "files" && !message.requestId) {
    state.files = message.files || [];
    renderFiles();
  } else if (message.type === "download-start") {
    if (state.pending.has(message.requestId)) {
      state.pending.get(message.requestId).resolve(message);
      state.pending.delete(message.requestId);
    }
  }
}

function requestControl(payload) {
  const requestId = newID();
  const message = { ...payload, requestId };
  return new Promise((resolve, reject) => {
    const timeout = setTimeout(() => {
      state.pending.delete(requestId);
      reject(new Error("A 主机响应超时"));
    }, 30 * 60 * 1000);
    state.pending.set(requestId, {
      resolve: value => { clearTimeout(timeout); resolve(value); },
      reject: error => { clearTimeout(timeout); reject(error); }
    });
    state.control.send(JSON.stringify(message));
  });
}

async function requestFiles() {
  if (!state.connected || state.control?.readyState !== "open") return;
  try {
    const payload = await requestControl({ type: "list" });
    state.files = payload.files || [];
    renderFiles();
  } catch (error) {
    toast(error.message, "error");
  }
}

function hashFile(file, onProgress, signal) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new CancelledUploadError());
      return;
    }
    const worker = new Worker("/sha256-worker.js");
    let settled = false;
    const finish = callback => value => {
      if (settled) return;
      settled = true;
      signal?.removeEventListener("abort", abort);
      worker.terminate();
      callback(value);
    };
    const abort = () => finish(reject)(new CancelledUploadError());
    worker.onmessage = event => {
      if (event.data.type === "progress") onProgress(event.data.loaded, event.data.total);
      if (event.data.type === "done") finish(resolve)(event.data.hash);
      if (event.data.type === "error") finish(reject)(new Error(event.data.message));
    };
    worker.onerror = event => finish(reject)(new Error(event.message || "哈希计算失败"));
    signal?.addEventListener("abort", abort, { once: true });
    worker.postMessage({ type: "hash", file });
  });
}

function createTask(file, options = {}) {
  const root = document.createElement("div");
  root.className = "task";
  root.innerHTML = `
    <div class="file-badge"></div>
    <div class="task-body">
      <div class="task-topline">
        <span class="task-name"></span>
        <span class="task-percent">0%</span>
      </div>
      <div class="progress-track"><div class="progress-bar"></div></div>
      <div class="task-meta"><span class="task-size"></span><span class="task-speed"></span></div>
    </div>
    <div class="task-side">
      <span class="task-state">等待中</span>
      <div class="task-actions">
        <button class="task-action reselect-task" type="button" hidden>重新选择</button>
        <button class="task-action pause-task" type="button" hidden>暂停</button>
        <button class="task-action cancel-task" type="button">取消</button>
      </div>
    </div>
  `;
  const task = {
    file,
    name: options.name || file.name,
    size: options.size ?? file.size,
    status: options.status || "queued",
    progress: options.progress || 0,
    received: options.received || 0,
    totalBytes: options.totalBytes || options.size || file.size,
    speed: 0,
    samples: [], message: "等待 P2P 通道",
    paused: false, cancelled: false, controller: new AbortController(),
    nodes: {
      root, badge: root.querySelector(".file-badge"), name: root.querySelector(".task-name"),
      percent: root.querySelector(".task-percent"), bar: root.querySelector(".progress-bar"),
      size: root.querySelector(".task-size"), speed: root.querySelector(".task-speed"),
      state: root.querySelector(".task-state"), pause: root.querySelector(".pause-task"),
      cancel: root.querySelector(".cancel-task"), reselect: root.querySelector(".reselect-task")
    }
  };
  task.nodes.badge.textContent = fileExtension(task.name);
  task.nodes.name.textContent = task.name;
  task.nodes.size.textContent = formatBytes(task.size);
  task.nodes.reselect.addEventListener("click", () => {
    state.reselectTask = task;
    el.fileInput.click();
  });
  task.nodes.pause.addEventListener("click", () => toggleTaskPause(task));
  task.nodes.cancel.addEventListener("click", () => cancelTask(task));
  el.queue.append(root);
  state.tasks.push(task);
  renderTask(task);
  if (!options.restore) processQueue();
  return task;
}

function addFiles(fileList) {
  for (const file of fileList) {
    if (file.size > state.info.maxUpload) {
      toast(`${file.name} 超出单文件上限`, "error");
      continue;
    }
    let task = state.reselectTask;
    state.reselectTask = null;
    if (!task || task.name !== file.name || task.size !== file.size) {
      task = state.tasks.find(item =>
        item.status === "needs-file" && item.name === file.name && item.size === file.size);
    }
    if (task) {
      task.file = file;
      task.status = "queued";
      task.cancelled = false;
      task.paused = false;
      task.controller = new AbortController();
      task.message = "正在恢复上传";
      task.nodes.badge.textContent = fileExtension(file.name);
      task.nodes.name.textContent = file.name;
      task.nodes.size.textContent = `${formatBytes(task.received)} / ${formatBytes(task.size)}`;
      renderTask(task);
    } else {
      createTask(file);
    }
  }
  processQueue();
}

function renderTask(task) {
  const n = task.nodes;
  n.root.classList.toggle("done", task.status === "done" || task.status === "instant");
  n.root.classList.toggle("error", task.status === "error");
  n.bar.classList.toggle("instant", task.status === "instant");
  n.percent.textContent = task.status === "instant" ? "秒传" : `${Math.floor(task.progress)}%`;
  n.bar.style.width = `${Math.max(0, Math.min(100, task.progress))}%`;
  n.state.textContent = {
    queued: "等待中", hashing: "计算哈希", uploading: "P2P 传输",
    verifying: "校验中", instant: "已秒传", done: "已完成", error: "失败",
    cancelled: "已取消", "needs-file": "需要文件"
  }[task.status] || task.status;
  n.reselect.hidden = task.status !== "needs-file";
  n.pause.hidden = task.status !== "uploading" || task.cancelled;
  n.pause.textContent = task.paused ? "继续" : "暂停";
  n.cancel.hidden = !["queued", "hashing", "uploading", "needs-file"].includes(task.status);
  n.cancel.disabled = task.cancelled;
  n.cancel.textContent = task.cancelled ? "停止中…" : "取消";
  n.root.classList.toggle("cancelled", task.status === "cancelled");
  if (task.status === "uploading" && task.speed > 0) {
    const remaining = Math.max(0, task.totalBytes - task.received) / task.speed;
    n.speed.textContent = `↑ ${formatRate(task.speed)} · 剩余 ${formatDuration(remaining)}`;
    n.speed.classList.add("live");
  } else if (task.status === "done" && task.averageSpeed > 0) {
    n.speed.textContent = `平均 ↑ ${formatRate(task.averageSpeed)}`;
    n.speed.classList.remove("live");
  } else {
    n.speed.textContent = task.message;
    n.speed.classList.remove("live");
  }
  scheduleTaskPersistence();
}

let taskPersistenceTimer = 0;

function scheduleTaskPersistence() {
  clearTimeout(taskPersistenceTimer);
  taskPersistenceTimer = setTimeout(persistTasks, 250);
}

function persistTasks() {
  const snapshots = state.tasks.slice(-12).map(task => ({
    name: task.name,
    size: task.size,
    progress: task.progress,
    received: task.received,
    totalBytes: task.totalBytes,
    status: ["queued", "hashing", "uploading", "verifying"].includes(task.status)
      ? "needs-file"
      : task.status,
    message: task.message
  }));
  if (snapshots.length) {
    sessionStorage.setItem("filedrop.uploadTasks", JSON.stringify(snapshots));
  } else {
    sessionStorage.removeItem("filedrop.uploadTasks");
  }
}

function restoreTasks() {
  let snapshots = [];
  try {
    snapshots = JSON.parse(sessionStorage.getItem("filedrop.uploadTasks") || "[]");
  } catch {
    return;
  }
  for (const snapshot of snapshots) {
    if (!snapshot?.name || !snapshot?.size) continue;
    const placeholder = new File([], snapshot.name);
    const task = createTask(placeholder, {
      name: snapshot.name,
      size: snapshot.size,
      progress: snapshot.progress,
      received: snapshot.received,
      totalBytes: snapshot.totalBytes || snapshot.size,
      status: snapshot.status === "needs-file" ? "needs-file" : snapshot.status,
      restore: true
    });
    task.file = null;
    task.message = snapshot.status === "needs-file"
      ? "刷新前任务已暂停，请重新选择同一文件继续"
      : snapshot.message || "任务已恢复";
    task.nodes.size.textContent = `${formatBytes(task.received)} / ${formatBytes(task.totalBytes)}`;
    renderTask(task);
  }
}

function toggleTaskPause(task) {
  if (task.status !== "uploading" || task.cancelled) return;
  task.paused = !task.paused;
  task.speed = 0;
  if (!task.paused) {
    task.samples = [{ time: performance.now(), bytes: task.received }];
    task.message = "继续传输";
  } else {
    task.message = "已暂停，已传分片会保留";
  }
  renderTask(task);
}

function cancelTask(task) {
  if (!["queued", "hashing", "uploading"].includes(task.status) || task.cancelled) return;
  task.cancelled = true;
  task.paused = false;
  task.controller.abort();
  if (task.status === "queued") {
    task.status = "cancelled";
    task.message = "已取消，可稍后重新选择文件续传";
  } else {
    task.message = task.status === "uploading" ? "正在安全停止当前分片…" : "正在取消…";
  }
  renderTask(task);
  if (task.status === "cancelled") processQueue();
}

async function waitWhilePaused(task) {
  while (task.paused && !task.cancelled) {
    await new Promise(resolve => setTimeout(resolve, 180));
  }
  if (task.cancelled) throw new CancelledUploadError();
}

function ensureTaskActive(task) {
  if (task.cancelled) throw new CancelledUploadError();
}

async function processQueue() {
  if (state.activeTask || !state.connected) return;
  const task = state.tasks.find(item => item.status === "queued");
  if (!task) return;
  state.activeTask = 1;
  try {
    await transferFile(task);
  } catch (error) {
    if (error instanceof CancelledUploadError || task.cancelled) {
      task.status = "cancelled";
      task.speed = 0;
      task.message = "已取消，重新选择同一文件可继续续传";
      renderTask(task);
      return;
    }
    console.error(error);
    task.status = "error";
    task.message = error.message || "传输失败";
    renderTask(task);
    toast(task.message, "error");
  } finally {
    state.activeTask = 0;
    processQueue();
  }
}

async function transferFile(task) {
  if (!task.file) {
    task.status = "needs-file";
    task.message = "请重新选择同一文件以继续";
    renderTask(task);
    return;
  }
  task.status = "hashing";
  task.message = "流式计算 SHA-256";
  renderTask(task);
  const hash = await hashFile(task.file, (loaded, total) => {
    task.progress = total ? loaded / total * 100 : 100;
    task.message = `计算 SHA-256 · ${formatBytes(loaded)}`;
    renderTask(task);
  }, task.controller.signal);
  ensureTaskActive(task);

  task.message = "向 A 主机登记文件";
  renderTask(task);
  const init = await requestControl({
    type: "init",
    name: task.name,
    size: task.size,
    chunkSize: 1024 * 1024,
    sha256: hash
  });
  ensureTaskActive(task);
  if (init.instant) {
    task.status = "instant";
    task.progress = 100;
    task.message = `A 主机已有相同文件：${init.file.name}`;
    renderTask(task);
    requestFiles();
    return;
  }

  const upload = init.upload;
  const received = new Set(upload.receivedChunks);
  task.status = "uploading";
  task.received = upload.receivedBytes;
  task.totalBytes = upload.size;
  task.runStartBytes = upload.receivedBytes;
  task.transferStartedAt = performance.now();
  task.progress = upload.size ? task.received / upload.size * 100 : 100;
  task.samples = [{ time: performance.now(), bytes: task.received }];
  task.message = upload.resumed
    ? `从 ${formatBytes(task.received)} 处续传`
    : `${state.info.maxParallel} 路并发直传`;
  task.nodes.size.textContent = `${formatBytes(task.received)} / ${formatBytes(upload.size)}`;
  renderTask(task);

  const missing = [];
  for (let index = 0; index < upload.totalChunks; index++) {
    if (!received.has(index)) missing.push(index);
  }
  let cursor = 0;
  const workers = state.uploadLanes.map(async (channel, laneIndex) => {
    while (cursor < missing.length) {
      ensureTaskActive(task);
      await waitWhilePaused(task);
      ensureTaskActive(task);
      const index = missing[cursor++];
      await sendChunk(task, channel, index, upload);
      task.received += Math.min(upload.chunkSize, upload.size - index * upload.chunkSize);
      task.progress = Math.min(99.5, task.received / upload.size * 100);
      addSpeed(task);
      task.nodes.size.textContent = `${formatBytes(task.received)} / ${formatBytes(upload.size)}`;
      task.message = `${state.info.maxParallel} 路并发 · 通道 ${laneIndex + 1}`;
      renderTask(task);
    }
  });
  const results = await Promise.allSettled(workers);
  if (task.cancelled) throw new CancelledUploadError();
  const failure = results.find(result => result.status === "rejected");
  if (failure) throw failure.reason;
  task.uploadFinishedAt = performance.now();

  task.status = "verifying";
  task.progress = 100;
  task.message = "A 主机正在执行 SHA-256 校验";
  renderTask(task);
  const completed = await requestControl({ type: "finalize" });
  task.status = "done";
  task.progress = 100;
  const elapsed = Math.max(1, (task.uploadFinishedAt - task.transferStartedAt) / 1000);
  task.averageSpeed = Math.max(0, (task.received - task.runStartBytes) / elapsed);
  task.message = completed.deduped
    ? `合并到已有文件：${completed.file.name}`
    : `SHA-256 ${completed.sha256.slice(0, 12)}…`;
  renderTask(task);
  toast(`已到达 A 主机：${completed.file.name}`);
  requestFiles();
}

async function waitForChannel(channel) {
  if (channel.bufferedAmount < 1024 * 1024) return;
  await new Promise(resolve => {
    const timeout = setTimeout(resolve, 100);
    channel.addEventListener("bufferedamountlow", () => {
      clearTimeout(timeout);
      resolve();
    }, { once: true });
  });
}

async function sendChunk(task, channel, index, upload) {
  const start = index * upload.chunkSize;
  const end = Math.min(start + upload.chunkSize, upload.size);
  const partSize = 64 * 1024;
  const ack = new Promise((resolve, reject) => {
    state.ackWaiters.set(index, { resolve, reject });
  });
  let offset = 0;
  while (offset < end - start) {
    await waitForChannel(channel);
    const partEnd = Math.min(offset + partSize, end - start);
    const data = new Uint8Array(await task.file.slice(start + offset, start + partEnd).arrayBuffer());
    const frame = new Uint8Array(8 + data.length);
    new DataView(frame.buffer).setUint32(0, index);
    new DataView(frame.buffer).setUint32(4, offset);
    frame.set(data, 8);
    channel.send(frame.buffer);
    offset = partEnd;
  }
  await ack;
}

function addSpeed(task) {
  const now = performance.now();
  task.samples.push({ time: now, bytes: task.received });
  const cutoff = now - 5000;
  while (task.samples.length > 2 && task.samples[0].time < cutoff) task.samples.shift();
  const first = task.samples[0];
  const last = task.samples[task.samples.length - 1];
  const elapsed = Math.max(1, last.time - first.time);
  task.speed = Math.max(0, (last.bytes - first.bytes) * 1000 / elapsed);
}

async function startDownload(file) {
  if (!state.connected) return;
  if (state.download && !state.download.finished) {
    if (performance.now() - state.download.lastActivity < 45000) {
      renderDownloadTask();
      toast("已有下载任务正在进行，可在文件列表上方查看或取消", "error");
      return;
    }
    await abortDownload("上一次下载长时间无数据，已自动取消");
  }
  try {
    let writer = null;
    let memoryParts = null;
    let tempHandle = null;
    let tempRoot = null;
    let tempName = null;
    let directSave = false;
    let streamPort = null;
    let streamId = null;
    if ("showSaveFilePicker" in window) {
      try {
        const handle = await window.showSaveFilePicker({ suggestedName: file.name });
        writer = await handle.createWritable();
        directSave = true;
      } catch (error) {
        if (error.name === "AbortError") throw error;
      }
    }
    if (!writer) {
      const serviceWorker = await ensureStreamWorker();
      if (serviceWorker) {
        streamId = newID();
        const channel = new MessageChannel();
        streamPort = channel.port1;
        const registered = new Promise((resolve, reject) => {
          const timeout = setTimeout(() => reject(new Error("下载流初始化超时")), 5000);
          streamPort.onmessage = event => {
            if (event.data?.type === "registered") {
              clearTimeout(timeout);
              resolve();
            } else if (event.data?.type === "cancelled") {
              abortDownload("下载已取消", false);
            }
          };
        });
        serviceWorker.postMessage({
          type: "register",
          id: streamId,
          filename: file.name,
          size: file.size
        }, [channel.port2]);
        try {
          await registered;
        } catch {
          streamPort = null;
          streamId = null;
        }
      }
    }
    if (!writer && !streamPort) {
      try {
        if (navigator.storage?.getDirectory) {
          tempRoot = await navigator.storage.getDirectory();
          tempName = `.filedrop-download-${Date.now()}-${file.name.replace(/[^\w.-]+/g, "_")}`;
          tempHandle = await tempRoot.getFileHandle(tempName, { create: true });
          writer = await tempHandle.createWritable();
        }
      } catch {
        writer = null;
        tempHandle = null;
      }
      if (!writer) {
        memoryParts = [];
        toast("当前为兼容下载模式，大文件需要足够的浏览器临时存储空间");
      }
    }
    state.download = {
      file, writer, memoryParts, tempHandle, tempRoot, tempName, directSave, streamPort, streamId,
      writeQueue: Promise.resolve(), received: 0, size: file.size,
      startedAt: performance.now(), lastActivity: performance.now(), state: "接收中"
    };
    renderDownloadTask();
    if (streamPort) {
      const link = document.createElement("a");
      link.href = `/__filedrop_stream/${encodeURIComponent(streamId)}`;
      link.download = file.name;
      document.body.append(link);
      link.click();
      link.remove();
    }
    const start = await requestControl({ type: "download", name: file.name });
    if (start.size !== undefined) state.download.size = start.size;
    toast(`开始读取 ${file.name}`);
  } catch (error) {
    if (error.name !== "AbortError") toast(error.message, "error");
    await abortDownload(error.message || "下载失败", false);
  }
}

async function ensureStreamWorker() {
  if (!window.isSecureContext || !("serviceWorker" in navigator)) return null;
  try {
    await navigator.serviceWorker.register("/stream-sw.js", { scope: "/" });
    const registration = await navigator.serviceWorker.ready;
    if (!navigator.serviceWorker.controller) {
      await new Promise(resolve => {
        const timeout = setTimeout(resolve, 2500);
        navigator.serviceWorker.addEventListener("controllerchange", () => {
          clearTimeout(timeout);
          resolve();
        }, { once: true });
      });
    }
    return navigator.serviceWorker.controller;
  } catch {
    return null;
  }
}

function receiveDownloadFrame(raw) {
  const download = state.download;
  if (!download) return;
  const bytes = raw instanceof ArrayBuffer ? new Uint8Array(raw) : new Uint8Array(raw.data || []);
  if (bytes.length < 4) return;
  if (new DataView(bytes.buffer, bytes.byteOffset, 4).getUint32(0) === 0xFFFFFFFF) {
    finishDownload();
    return;
  }
  const data = bytes.subarray(4);
  download.received += data.length;
  download.lastActivity = performance.now();
  download.state = "接收中";
  if (download.streamPort) {
    const copy = data.slice();
    download.streamPort.postMessage({ type: "chunk", data: copy.buffer }, [copy.buffer]);
    return;
  }
  download.writeQueue = download.writeQueue.then(async () => {
    if (download.writer) {
      await download.writer.write(data);
    } else {
      download.memoryParts.push(data);
    }
  });
}

async function finishDownload() {
  const download = state.download;
  if (!download) return;
  try {
    await download.writeQueue;
    if (download.streamPort) {
      download.streamPort.postMessage({ type: "done" });
      download.finished = true;
      download.state = "已交给浏览器";
      renderDownloadTask();
      toast(`下载完成：${download.file.name}`);
      setTimeout(() => {
        if (state.download === download) {
          state.download = null;
          renderDownloadTask();
        }
      }, 2500);
      return;
    }
    if (download.writer) {
      await download.writer.close();
      if (download.directSave) {
        toast(`下载完成：${download.file.name}`);
      } else if (download.tempHandle) {
        const file = await download.tempHandle.getFile();
        triggerBlobDownload(file, download.file.name);
        toast(`下载已发送到浏览器：${download.file.name}`);
      }
    } else {
      const blob = new Blob(download.memoryParts);
      triggerBlobDownload(blob, download.file.name);
      toast(`下载已发送到浏览器：${download.file.name}`);
    }
    download.finished = true;
    download.state = "已交给浏览器";
    renderDownloadTask();
    setTimeout(() => {
      if (state.download === download) {
        state.download = null;
        renderDownloadTask();
      }
    }, 2500);
  } catch (error) {
    await abortDownload(error.message || "下载保存失败");
  } finally {
    if (download.tempHandle && download.tempRoot && download.tempName) {
      setTimeout(() => {
        download.tempRoot.removeEntry(download.tempName).catch(() => {});
      }, 120000);
    }
  }
}

function triggerBlobDownload(blob, name) {
  const link = document.createElement("a");
  link.href = URL.createObjectURL(blob);
  link.download = name;
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 60000);
}

async function abortDownload(message, notify = true) {
  const download = state.download;
  if (!download) {
    renderDownloadTask();
    return;
  }
  state.download = null;
  try {
    state.control?.send(JSON.stringify({ type: "cancel-download", requestId: newID() }));
  } catch {}
  try {
    if (download.writer && !download.finished) await download.writer.abort();
  } catch {}
  try {
    download.streamPort?.postMessage({ type: "error", message: message || "下载已取消" });
  } catch {}
  if (download.tempRoot && download.tempName) {
    download.tempRoot.removeEntry(download.tempName).catch(() => {});
  }
  renderDownloadTask();
  if (notify && message) toast(message, "error");
}

function renderDownloadTask() {
  const download = state.download;
  el.downloadQueue.replaceChildren();
  if (!download) return;
  const elapsed = Math.max(0.2, (performance.now() - download.startedAt) / 1000);
  const speed = download.received / elapsed;
  const progress = download.size ? Math.min(100, download.received / download.size * 100) : 0;
  const row = document.createElement("div");
  row.className = "download-task";
  const body = document.createElement("div");
  const title = document.createElement("strong");
  title.textContent = `读取：${download.file.name}`;
  const track = document.createElement("div");
  track.className = "progress-track";
  const bar = document.createElement("div");
  bar.className = "progress-bar";
  bar.style.width = `${progress}%`;
  track.append(bar);
  const detail = document.createElement("small");
  detail.textContent = `${download.state} · ${formatBytes(download.received)} / ${formatBytes(download.size)} · ${formatRate(speed)}`;
  body.append(title, track, detail);
  const cancel = document.createElement("button");
  cancel.type = "button";
  cancel.textContent = download.finished ? "完成" : "取消";
  cancel.disabled = download.finished;
  cancel.addEventListener("click", () => abortDownload("下载已取消"));
  row.append(body, cancel);
  el.downloadQueue.append(row);
}

setInterval(() => {
  if (!state.download) return;
  if (!state.download.finished && performance.now() - state.download.lastActivity > 45000) {
    abortDownload("下载超过 45 秒没有数据，已自动取消");
    return;
  }
  renderDownloadTask();
}, 500);

function renderFiles() {
  el.fileList.replaceChildren();
  const total = state.files.reduce((sum, file) => sum + file.size, 0);
  el.fileCount.textContent = `${state.files.length} 个文件`;
  el.totalSize.textContent = formatBytes(total);
  if (!state.files.length) {
    el.fileList.innerHTML = '<div class="empty-state"><p>A 主机还没有接收文件</p></div>';
    return;
  }
  const fragment = document.createDocumentFragment();
  for (const file of state.files) {
    const row = document.createElement("div");
    row.className = "file-row";
    const badge = document.createElement("span");
    badge.className = "file-badge";
    badge.textContent = fileExtension(file.name);
    const identity = document.createElement("div");
    identity.innerHTML = '<div class="file-name"></div><div class="file-hash"></div>';
    identity.querySelector(".file-name").textContent = file.name;
    identity.querySelector(".file-hash").textContent = `SHA-256 ${file.sha256?.slice(0, 20) || "未建立索引"}…`;
    const size = document.createElement("span");
    size.className = "file-size";
    size.textContent = formatBytes(file.size);
    const date = document.createElement("span");
    date.className = "file-date";
    date.textContent = new Intl.DateTimeFormat("zh-CN", { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }).format(new Date(file.modifiedAt));
    const button = document.createElement("button");
    button.className = "download-button";
    button.type = "button";
    button.title = `读取 ${file.name}`;
    button.dataset.file = file.name;
    button.innerHTML = '<svg viewBox="0 0 24 24"><path d="M12 4v11m0 0 4.5-4.5M12 15l-4.5-4.5M5 19.5h14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>';
    row.append(badge, identity, size, date, button);
    fragment.append(row);
  }
  el.fileList.append(fragment);
}

function disconnectPeer() {
  if (state.download && !state.download.finished) {
    abortDownload("连接已断开，下载已取消", false);
  }
  if (state.pc) state.pc.close();
  state.pc = null;
  state.control = null;
  state.uploadLanes = [];
  state.downloadChannel = null;
  state.connected = false;
  state.authenticated = false;
  state.selectedHost = null;
  state.files = [];
  clearSavedSession();
  el.dropzone.disabled = true;
  el.roomCode.textContent = "—";
  renderFiles();
  setConnection("online", "C 已登录", "请选择要连接的 A 主机", "连接文件前需要输入 A 主机的独立连接密码。");
}

function saveSession(host, connectPassword) {
  if (!host || !connectPassword) return;
  sessionStorage.setItem("filedrop.hostSession", JSON.stringify({
    roomId: host.roomId,
    hostName: host.name || "A 主机",
    connectPassword
  }));
}

function loadSavedSession() {
  try {
    const value = JSON.parse(sessionStorage.getItem("filedrop.hostSession") || "null");
    return value?.roomId && value?.connectPassword ? value : null;
  } catch {
    return null;
  }
}

function clearSavedSession() {
  sessionStorage.removeItem("filedrop.hostSession");
}

el.roomCode.textContent = state.room ? `${state.room.slice(0, 8)}…` : "无";
async function copyField(input, button, label) {
  try {
    await navigator.clipboard.writeText(input.value);
    button.textContent = "已复制";
    setTimeout(() => { button.textContent = label; }, 1300);
  } catch {
    input.select();
    document.execCommand("copy");
  }
}
el.copyHostKey.addEventListener("click", () => copyField(el.hostAccessKey, el.copyHostKey, "复制 Key"));
el.copyHostLink.addEventListener("click", () => copyField(el.hostAccessLink, el.copyHostLink, "复制链接"));
el.refreshHostKey.addEventListener("click", refreshHostAccess);
el.logout.addEventListener("click", async () => {
  if (state.pc) state.pc.close();
  clearSavedSession();
  sessionStorage.removeItem("filedrop.uploadTasks");
  try {
    await fetch("/api/logout", { method: "POST" });
  } finally {
    location.replace("/login");
  }
});
window.addEventListener("pagehide", persistTasks);
el.connectButton.addEventListener("click", () => {
  if (state.pc) {
    disconnectPeer();
    loadHosts();
  } else if (state.selectedHost) {
    openConnectDialog(state.selectedHost);
  } else {
    loadHosts();
  }
});
el.refreshHosts.addEventListener("click", () => loadHosts());
el.connectForm.addEventListener("submit", event => {
  event.preventDefault();
  const password = el.hostPassword.value;
  if (password.length < 8) {
    el.hostPasswordError.textContent = "连接密码至少需要 8 位";
    return;
  }
  state.connectPassword = password;
  el.connectDialog.close();
  connect();
});
el.cancelConnect.addEventListener("click", () => el.connectDialog.close());
el.refresh.addEventListener("click", requestFiles);
el.dropzone.addEventListener("click", () => el.fileInput.click());
el.fileInput.addEventListener("change", () => {
  addFiles(el.fileInput.files);
  el.fileInput.value = "";
});
el.fileList.addEventListener("click", event => {
  const button = event.target.closest("[data-file]");
  if (!button) return;
  const file = state.files.find(item => item.name === button.dataset.file);
  if (file) startDownload(file);
});

let dragDepth = 0;
document.addEventListener("dragenter", event => {
  if (!event.dataTransfer?.types.includes("Files") || !state.connected) return;
  event.preventDefault(); dragDepth++;
  el.dropOverlay.classList.add("visible");
});
document.addEventListener("dragover", event => {
  if (event.dataTransfer?.types.includes("Files")) event.preventDefault();
});
document.addEventListener("dragleave", event => {
  dragDepth = Math.max(0, dragDepth - 1);
  if (!dragDepth) el.dropOverlay.classList.remove("visible");
});
document.addEventListener("drop", event => {
  if (!state.connected || !event.dataTransfer?.files.length) return;
  event.preventDefault(); dragDepth = 0;
  el.dropOverlay.classList.remove("visible");
  addFiles(event.dataTransfer.files);
});

restoreTasks();
api("/api/info").then(info => {
  state.info = info;
  applyHostAccess(info);
  el.logout.hidden = !info.authEnabled;
  el.uploadLimit.textContent = `单文件上限 ${formatBytes(info.maxUpload)}`;
  loadHosts(Boolean(state.room));
}).catch(error => {
  setConnection("offline", "信令不可用", "无法读取信令配置", error.message);
});
setInterval(() => {
  if (!state.redirecting && !state.connected && !state.connecting && !el.connectDialog.open) {
    loadHosts();
  }
}, 5000);
setInterval(() => {
  if (!el.hostAccessPanel.hidden && !state.redirecting) {
    refreshHostAccess();
  }
}, 5000);
