"use strict";

const streams = new Map();

self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", event => event.waitUntil(self.clients.claim()));

self.addEventListener("message", event => {
  const message = event.data || {};
  if (message.type !== "register" || !message.id || !event.ports[0]) {
    return;
  }
  const port = event.ports[0];
  let controller;
  let inactivityTimer;
  const resetTimer = () => {
    clearTimeout(inactivityTimer);
    inactivityTimer = setTimeout(() => {
      controller?.error(new Error("Download stream timed out"));
      streams.delete(message.id);
    }, 45000);
  };
  const stream = new ReadableStream({
    start(value) {
      controller = value;
      resetTimer();
    },
    cancel() {
      clearTimeout(inactivityTimer);
      streams.delete(message.id);
      port.postMessage({ type: "cancelled" });
    }
  });
  streams.set(message.id, {
    filename: message.filename || "download.bin",
    size: message.size,
    stream
  });
  port.onmessage = event => {
    const chunk = event.data || {};
    if (chunk.type === "chunk" && chunk.data) {
      resetTimer();
      controller.enqueue(new Uint8Array(chunk.data));
    } else if (chunk.type === "done") {
      clearTimeout(inactivityTimer);
      controller.close();
      streams.delete(message.id);
      port.postMessage({ type: "completed" });
    } else if (chunk.type === "error") {
      clearTimeout(inactivityTimer);
      controller.error(new Error(chunk.message || "Download failed"));
      streams.delete(message.id);
    }
  };
  port.postMessage({ type: "registered" });
  port.start();
});

self.addEventListener("fetch", event => {
  const url = new URL(event.request.url);
  const prefix = "/__filedrop_stream/";
  if (!url.pathname.startsWith(prefix)) {
    return;
  }
  const id = url.pathname.slice(prefix.length);
  const entry = streams.get(id);
  if (!entry) {
    event.respondWith(new Response("Download not found", { status: 404 }));
    return;
  }
  const encodedName = encodeURIComponent(entry.filename).replace(/'/g, "%27");
  event.respondWith(new Response(entry.stream, {
    headers: {
      "Content-Type": "application/octet-stream",
      "Content-Length": String(entry.size || ""),
      "Content-Disposition": `attachment; filename*=UTF-8''${encodedName}`,
      "Cache-Control": "no-store"
    }
  }));
});
