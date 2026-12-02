"use strict";

const state = {
  info: {
    chunkSize: 8 * 1024 * 1024,
    maxUpload: 1024 ** 4,
    maxParallel: 4
  },
  tasks: [],
  activeTasks: 0,
  files: [],
  queueLimit: 2,
  redirecting: false
};

function newID() {
  if (globalThis.crypto?.randomUUID) return crypto.randomUUID();
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}-${Math.random().toString(36).slice(2)}`;
}

const elements = {
  connection: document.querySelector("#connection"),
  connectionText: document.querySelector("#connection-text"),
  uploadLimit: document.querySelector("#upload-limit"),
  dropzone: document.querySelector("#dropzone"),
  fileInput: document.querySelector("#file-input"),
  queue: document.querySelector("#queue"),
  fileList: document.querySelector("#file-list"),
  fileCount: document.querySelector("#file-count"),
  totalSize: document.querySelector("#total-size"),
  search: document.querySelector("#file-search"),
  refresh: document.querySelector("#refresh-files"),
  footerStatus: document.querySelector("#footer-status"),
  toastRegion: document.querySelector("#toast-region"),
  dropOverlay: document.querySelector("#drop-overlay"),
  sharePanel: document.querySelector("#share-panel"),
  joinURL: document.querySelector("#join-url"),
  copyJoinURL: document.querySelector("#copy-join-url"),
  shareStatus: document.querySelector("#share-status"),
  logout: document.querySelector("#logout-button")
};

function formatBytes(value) {
  if (!Number.isFinite(value) || value <= 0) {
    return "0 B";
  }
  const units = ["B", "KB", "MB", "GB", "TB"];
  const index = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const number = value / 1024 ** index;
  return `${number.toFixed(index === 0 || number >= 100 ? 0 : 1)} ${units[index]}`;
}

function formatRate(value) {
  return `${formatBytes(value)}/s`;
}

function fileExtension(name) {
  const index = name.lastIndexOf(".");
  if (index <= 0 || index === name.length - 1) {
    return "FILE";
  }
  return name.slice(index + 1, index + 5).toUpperCase();
}

function formatDate(value) {
  return new Intl.DateTimeFormat("zh-CN", {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit"
  }).format(new Date(value));
}

async function api(url, options = {}) {
  const headers = new Headers(options.headers || {});
  if (options.body && typeof options.body === "string" && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }
  const response = await fetch(url, { ...options, headers });
  if (response.status === 401) {
    state.redirecting = true;
    const next = `${location.pathname}${location.search}`;
    location.replace(`/login?next=${encodeURIComponent(next)}`);
    throw new Error("登录已过期");
  }
  const contentType = response.headers.get("content-type") || "";
  const payload = contentType.includes("application/json") ? await response.json() : null;
  if (!response.ok) {
    const error = new Error(payload?.error || `请求失败 (${response.status})`);
    error.status = response.status;
    error.payload = payload;
    throw error;
  }
  return payload;
}

async function retry(operation, attempts = 3, onRetry) {
  let lastError;
  for (let attempt = 1; attempt <= attempts; attempt++) {
    try {
      return await operation();
    } catch (error) {
      lastError = error;
      if (error.status && error.status < 500 && error.status !== 429) {
        throw error;
      }
      if (attempt < attempts) {
        onRetry?.(attempt, error);
        await new Promise(resolve => setTimeout(resolve, 450 * 2 ** (attempt - 1)));
      }
    }
  }
  throw lastError;
}

function setConnection(mode, text) {
  elements.connection.classList.remove("online", "offline");
  elements.connection.classList.add(mode);
  elements.connectionText.textContent = text;
}

function toast(message, type = "info") {
  const node = document.createElement("div");
  node.className = `toast ${type}`;
  node.textContent = message;
  elements.toastRegion.append(node);
  window.setTimeout(() => {
    node.style.opacity = "0";
    node.style.transform = "translateY(5px)";
    window.setTimeout(() => node.remove(), 220);
  }, 3600);
}

function createTask(file) {
  const task = {
    id: newID(),
    file,
    status: "queued",
    progress: 0,
    receivedBytes: 0,
    speed: 0,
    hash: "",
    message: "等待上传",
    samples: [],
    nodes: {}
  };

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
      <div class="task-meta">
        <span class="task-size"></span>
        <span class="task-speed"></span>
      </div>
    </div>
    <span class="task-state">等待中</span>
  `;
  task.nodes = {
    root,
    badge: root.querySelector(".file-badge"),
    name: root.querySelector(".task-name"),
    percent: root.querySelector(".task-percent"),
    bar: root.querySelector(".progress-bar"),
    size: root.querySelector(".task-size"),
    speed: root.querySelector(".task-speed"),
    state: root.querySelector(".task-state")
  };
  task.nodes.badge.textContent = fileExtension(file.name);
  task.nodes.name.textContent = file.name;
  task.nodes.name.title = file.name;
  task.nodes.size.textContent = formatBytes(file.size);
  task.nodes.speed.textContent = "准备中";
  elements.queue.append(root);
  state.tasks.push(task);
  renderTask(task);
  return task;
}

function renderTask(task) {
  const { nodes } = task;
  nodes.root.classList.toggle("done", task.status === "done" || task.status === "instant");
  nodes.root.classList.toggle("error", task.status === "error");
  nodes.bar.classList.toggle("instant", task.status === "instant");
  nodes.percent.textContent = task.status === "instant" ? "秒传" : `${Math.floor(task.progress)}%`;
  nodes.bar.style.width = `${Math.min(100, Math.max(0, task.progress))}%`;
  nodes.state.textContent = {
    queued: "等待中",
    hashing: "计算哈希",
    uploading: "传输中",
    verifying: "校验中",
    instant: "已秒传",
    done: "已完成",
    error: "失败"
  }[task.status] || task.status;

  if (task.status === "hashing") {
    nodes.speed.textContent = task.message || "读取文件以计算 SHA-256";
  } else if (task.status === "uploading") {
    nodes.speed.textContent = task.speed > 0
      ? `${formatRate(task.speed)} · ${task.message}`
      : task.message;
  } else if (task.status === "verifying") {
    nodes.speed.textContent = "服务端正在执行完整校验";
  } else if (task.status === "instant") {
    nodes.speed.textContent = "服务端已有相同文件，无需重复传输";
  } else if (task.status === "done") {
    nodes.speed.textContent = task.message || "SHA-256 校验通过";
  } else if (task.status === "error") {
    nodes.speed.textContent = task.message;
  }
}

function hashFile(file, onProgress) {
  return new Promise((resolve, reject) => {
    const worker = new Worker("/sha256-worker.js");
    let settled = false;
    const finish = callback => value => {
      if (settled) {
        return;
      }
      settled = true;
      worker.terminate();
      callback(value);
    };
    worker.onmessage = event => {
      const message = event.data;
      if (message.type === "progress") {
        onProgress(message.loaded, message.total);
      } else if (message.type === "done") {
        finish(resolve)(message.hash);
      } else if (message.type === "error") {
        finish(reject)(new Error(message.message));
      }
    };
    worker.onerror = event => {
      finish(reject)(new Error(event.message || "哈希计算失败"));
    };
    worker.postMessage({ type: "hash", file });
  });
}

function addSpeedSample(task) {
  const now = performance.now();
  task.samples.push({ time: now, bytes: task.receivedBytes });
  const cutoff = now - 5000;
  while (task.samples.length > 2 && task.samples[0].time < cutoff) {
    task.samples.shift();
  }
  const first = task.samples[0];
  const last = task.samples[task.samples.length - 1];
  const elapsed = Math.max(1, last.time - first.time);
  task.speed = Math.max(0, (last.bytes - first.bytes) * 1000 / elapsed);
}

async function uploadChunk(task, upload, index) {
  const start = index * upload.chunkSize;
  const end = Math.min(start + upload.chunkSize, upload.size);
  const length = end - start;

  await retry(async () => {
    const response = await fetch(`/api/uploads/${upload.id}/chunks/${index}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/octet-stream" },
      body: task.file.slice(start, end)
    });
    if (!response.ok) {
      let payload = null;
      try {
        payload = await response.json();
      } catch {
        // The status code still provides a useful error.
      }
      const error = new Error(payload?.error || `分片 ${index + 1} 上传失败`);
      error.status = response.status;
      throw error;
    }
  }, 4, attempt => {
    task.message = `分片重试 ${attempt}/3`;
    renderTask(task);
  });

  task.receivedBytes += length;
  task.progress = upload.size === 0 ? 100 : Math.min(99.5, task.receivedBytes / upload.size * 100);
  addSpeedSample(task);
  task.message = `${state.info.maxParallel} 路并发传输`;
  task.nodes.size.textContent = `${formatBytes(task.receivedBytes)} / ${formatBytes(upload.size)}`;
  renderTask(task);
}

async function runTask(task) {
  try {
    task.status = "hashing";
    task.message = "读取文件以计算 SHA-256";
    renderTask(task);
    task.hash = await hashFile(task.file, (loaded, total) => {
      task.progress = total === 0 ? 100 : loaded / total * 100;
      task.message = `计算 SHA-256 · ${formatBytes(loaded)} / ${formatBytes(total)}`;
      renderTask(task);
    });
    task.progress = 0;

    const check = await api("/api/files/check", {
      method: "POST",
      body: JSON.stringify({ sha256: task.hash, size: task.file.size })
    });
    if (check.exists) {
      task.status = "instant";
      task.progress = 100;
      task.message = `已有文件：${check.file.name}`;
      renderTask(task);
      await loadFiles(false);
      toast(`秒传完成：${check.file.name}`);
      return;
    }

    const created = await api("/api/uploads", {
      method: "POST",
      body: JSON.stringify({
        name: task.file.name,
        size: task.file.size,
        chunkSize: state.info.chunkSize,
        sha256: task.hash
      })
    });
    if (created.instant) {
      task.status = "instant";
      task.progress = 100;
      task.message = `已有文件：${created.file.name}`;
      renderTask(task);
      await loadFiles(false);
      toast(`秒传完成：${created.file.name}`);
      return;
    }

    const upload = created.upload;
    const received = new Set(upload.receivedChunks);
    task.receivedBytes = upload.receivedBytes;
    task.samples = [{ time: performance.now(), bytes: task.receivedBytes }];
    task.status = "uploading";
    task.progress = upload.size === 0 ? 100 : upload.receivedBytes / upload.size * 100;
    task.message = upload.resumed
      ? `从 ${formatBytes(upload.receivedBytes)} 处续传`
      : `${state.info.maxParallel} 路并发传输`;
    task.nodes.size.textContent = `${formatBytes(task.receivedBytes)} / ${formatBytes(upload.size)}`;
    renderTask(task);

    const missing = [];
    for (let index = 0; index < upload.totalChunks; index++) {
      if (!received.has(index)) {
        missing.push(index);
      }
    }
    let cursor = 0;
    const workerCount = Math.min(state.info.maxParallel, missing.length);
    const workers = Array.from({ length: workerCount }, async () => {
      while (cursor < missing.length) {
        const index = missing[cursor++];
        await uploadChunk(task, upload, index);
      }
    });
    await Promise.all(workers);

    task.status = "verifying";
    task.progress = 100;
    task.message = "完整文件 SHA-256 校验中";
    task.nodes.size.textContent = `${formatBytes(upload.size)} / ${formatBytes(upload.size)}`;
    renderTask(task);
    const finalized = await retry(() => api(`/api/uploads/${upload.id}/finalize`, {
      method: "POST"
    }), 2);
    task.status = "done";
    task.progress = 100;
    task.message = finalized.deduped
      ? `与已有文件合并：${finalized.file.name}`
      : `SHA-256 ${finalized.sha256.slice(0, 12)}…`;
    task.nodes.size.textContent = formatBytes(task.file.size);
    renderTask(task);
    toast(`上传完成：${finalized.file.name}`);
    await loadFiles(false);
  } catch (error) {
    console.error(error);
    task.status = "error";
    task.message = error.message || "上传失败，请重试";
    renderTask(task);
    toast(task.message, "error");
  }
}

function scheduleTasks() {
  while (state.activeTasks < state.queueLimit) {
    const next = state.tasks.find(task => task.status === "queued");
    if (!next) {
      break;
    }
    state.activeTasks++;
    next.status = "hashing";
    runTask(next).finally(() => {
      state.activeTasks--;
      scheduleTasks();
    });
  }
  elements.footerStatus.textContent = state.activeTasks > 0
    ? `${state.activeTasks} 个任务处理中 · 最多 ${state.info.maxParallel} 路并发`
    : "服务端存储 · 传输已就绪";
}

function addFiles(fileList) {
  const files = Array.from(fileList).filter(file => file.size <= state.info.maxUpload);
  const rejected = Array.from(fileList).length - files.length;
  if (rejected > 0) {
    toast(`${rejected} 个文件超出服务端大小限制`, "error");
  }
  for (const file of files) {
    createTask(file);
  }
  scheduleTasks();
}

async function loadFiles(showError = true) {
  try {
    const payload = await api("/api/files");
    state.files = payload.files;
    renderFiles();
    setConnection("online", "服务端在线");
    elements.footerStatus.textContent = state.activeTasks > 0
      ? `${state.activeTasks} 个任务处理中 · 最多 ${state.info.maxParallel} 路并发`
      : `服务端存储 · ${state.files.length} 个文件`;
  } catch (error) {
    if (state.redirecting) return;
    setConnection("offline", "连接中断");
    if (showError) {
      renderLibraryError();
      toast(error.message, "error");
    }
  }
}

function renderFiles() {
  const query = elements.search.value.trim().toLowerCase();
  const visible = state.files.filter(file => file.name.toLowerCase().includes(query));
  const total = state.files.reduce((sum, file) => sum + file.size, 0);
  elements.fileCount.textContent = `${state.files.length} 个文件`;
  elements.totalSize.textContent = formatBytes(total);
  elements.fileList.replaceChildren();

  if (!visible.length) {
    const empty = document.createElement("div");
    empty.className = "empty-state";
    empty.innerHTML = `
      <span class="empty-icon">
        <svg viewBox="0 0 24 24" aria-hidden="true">
          <path d="M4 7.5A1.5 1.5 0 0 1 5.5 6h4l2 2h7A1.5 1.5 0 0 1 20 9.5v7A1.5 1.5 0 0 1 18.5 18h-13A1.5 1.5 0 0 1 4 16.5z" fill="none" stroke="currentColor" stroke-width="1.6"/>
        </svg>
      </span>
      <p>${query ? "没有匹配的文件" : "服务端还没有接收文件"}</p>
    `;
    elements.fileList.append(empty);
    return;
  }

  const fragment = document.createDocumentFragment();
  for (const file of visible) {
    const row = document.createElement("div");
    row.className = "file-row";

    const badge = document.createElement("span");
    badge.className = "file-badge";
    badge.textContent = fileExtension(file.name);

    const identity = document.createElement("div");
    const name = document.createElement("div");
    name.className = "file-name";
    name.textContent = file.name;
    name.title = file.name;
    const hash = document.createElement("div");
    hash.className = "file-hash";
    hash.textContent = file.sha256 ? `SHA-256 ${file.sha256.slice(0, 20)}…` : "SHA-256 未建立索引";
    identity.append(name, hash);

    const size = document.createElement("span");
    size.className = "file-size";
    size.textContent = formatBytes(file.size);

    const date = document.createElement("span");
    date.className = "file-date";
    date.textContent = formatDate(file.modifiedAt);

    const download = document.createElement("a");
    download.className = "download-button";
    download.href = `/files/${encodeURIComponent(file.name)}`;
    download.download = file.name;
    download.title = `下载 ${file.name}`;
    download.setAttribute("aria-label", `下载 ${file.name}`);
    download.innerHTML = `
      <svg viewBox="0 0 24 24" aria-hidden="true">
        <path d="M12 4v11m0 0 4.5-4.5M12 15l-4.5-4.5M5 19.5h14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>
      </svg>
    `;
    row.append(badge, identity, size, date, download);
    fragment.append(row);
  }
  elements.fileList.append(fragment);
}

function renderLibraryError() {
  elements.fileList.replaceChildren();
  const empty = document.createElement("div");
  empty.className = "empty-state";
  empty.innerHTML = "<p>暂时无法读取文件列表，请检查服务端是否运行。</p>";
  elements.fileList.append(empty);
}

async function initialize() {
  try {
    state.info = await api("/api/info");
    elements.uploadLimit.textContent = `单文件上限 ${formatBytes(state.info.maxUpload)}`;
    if (state.info.peer?.joinUrl) {
      elements.sharePanel.hidden = false;
      elements.joinURL.value = state.info.peer.joinUrl;
      elements.shareStatus.textContent = state.info.peer.connected
        ? "信令已连接 · A 主机在线"
        : state.info.peer.error || "正在连接信令服务器";
    }
    elements.logout.hidden = !state.info.authEnabled;
    setConnection("online", "服务端在线");
  } catch (error) {
    setConnection("offline", "无法连接");
    toast(error.message, "error");
  }
  await loadFiles();
}

async function refreshPeerStatus() {
  if (!state.info.peer) return;
  try {
    const info = await api("/api/info");
    state.info.peer = info.peer;
    if (info.peer?.joinUrl) {
      elements.sharePanel.hidden = false;
      if (document.activeElement !== elements.joinURL) {
        elements.joinURL.value = info.peer.joinUrl;
      }
      elements.shareStatus.textContent = info.peer.connected
        ? `信令已连接 · ${info.peer.connections} 个 P2P 通道`
        : info.peer.error || "正在连接信令服务器";
    }
  } catch {
    elements.shareStatus.textContent = "无法读取 P2P 状态";
  }
}

let dragDepth = 0;
document.addEventListener("dragenter", event => {
  if (!event.dataTransfer?.types.includes("Files")) {
    return;
  }
  event.preventDefault();
  dragDepth++;
  elements.dropOverlay.classList.add("visible");
});

document.addEventListener("dragover", event => {
  if (event.dataTransfer?.types.includes("Files")) {
    event.preventDefault();
  }
});

document.addEventListener("dragleave", event => {
  if (!event.dataTransfer?.types.includes("Files")) {
    return;
  }
  dragDepth = Math.max(0, dragDepth - 1);
  if (dragDepth === 0) {
    elements.dropOverlay.classList.remove("visible");
  }
});

document.addEventListener("drop", event => {
  if (!event.dataTransfer?.files.length) {
    return;
  }
  event.preventDefault();
  dragDepth = 0;
  elements.dropOverlay.classList.remove("visible");
  addFiles(event.dataTransfer.files);
});

elements.dropzone.addEventListener("click", () => elements.fileInput.click());
elements.fileInput.addEventListener("change", () => {
  addFiles(elements.fileInput.files);
  elements.fileInput.value = "";
});
elements.search.addEventListener("input", renderFiles);
elements.refresh.addEventListener("click", () => loadFiles());
elements.copyJoinURL.addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(elements.joinURL.value);
    elements.copyJoinURL.textContent = "已复制";
    setTimeout(() => { elements.copyJoinURL.textContent = "复制链接"; }, 1600);
  } catch {
    elements.joinURL.select();
    document.execCommand("copy");
  }
});
elements.logout.addEventListener("click", async () => {
  sessionStorage.removeItem("filedrop.hostSession");
  sessionStorage.removeItem("filedrop.uploadTasks");
  try {
    await fetch("/api/logout", { method: "POST" });
  } finally {
    location.replace("/login");
  }
});
window.addEventListener("online", () => loadFiles(false));
window.addEventListener("offline", () => setConnection("offline", "网络离线"));

initialize();
setInterval(refreshPeerStatus, 5000);
