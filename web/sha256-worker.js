"use strict";

let createWasmSHA256 = null;
try {
  importScripts("/vendor/hash-wasm-sha256.umd.min.js");
  createWasmSHA256 = self.hashwasm?.createSHA256 || null;
} catch {
  // Fall back to the bundled incremental implementation.
}

const K = new Uint32Array([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5,
  0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3,
  0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc,
  0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7,
  0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13,
  0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3,
  0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5,
  0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208,
  0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2
]);

const W = new Uint32Array(64);

function rotateRight(value, amount) {
  return (value >>> amount) | (value << (32 - amount));
}

function transform(state, bytes, offset) {
  for (let i = 0; i < 16; i++) {
    const at = offset + i * 4;
    W[i] = ((bytes[at] << 24) | (bytes[at + 1] << 16) | (bytes[at + 2] << 8) | bytes[at + 3]) >>> 0;
  }
  for (let i = 16; i < 64; i++) {
    const w15 = W[i - 15];
    const w2 = W[i - 2];
    const s0 = (rotateRight(w15, 7) ^ rotateRight(w15, 18) ^ (w15 >>> 3)) >>> 0;
    const s1 = (rotateRight(w2, 17) ^ rotateRight(w2, 19) ^ (w2 >>> 10)) >>> 0;
    W[i] = (W[i - 16] + s0 + W[i - 7] + s1) >>> 0;
  }

  let a = state[0];
  let b = state[1];
  let c = state[2];
  let d = state[3];
  let e = state[4];
  let f = state[5];
  let g = state[6];
  let h = state[7];

  for (let i = 0; i < 64; i++) {
    const sum1 = (rotateRight(e, 6) ^ rotateRight(e, 11) ^ rotateRight(e, 25)) >>> 0;
    const choice = ((e & f) ^ (~e & g)) >>> 0;
    const temp1 = (h + sum1 + choice + K[i] + W[i]) >>> 0;
    const sum0 = (rotateRight(a, 2) ^ rotateRight(a, 13) ^ rotateRight(a, 22)) >>> 0;
    const majority = ((a & b) ^ (a & c) ^ (b & c)) >>> 0;
    const temp2 = (sum0 + majority) >>> 0;
    h = g;
    g = f;
    f = e;
    e = (d + temp1) >>> 0;
    d = c;
    c = b;
    b = a;
    a = (temp1 + temp2) >>> 0;
  }

  state[0] = (state[0] + a) >>> 0;
  state[1] = (state[1] + b) >>> 0;
  state[2] = (state[2] + c) >>> 0;
  state[3] = (state[3] + d) >>> 0;
  state[4] = (state[4] + e) >>> 0;
  state[5] = (state[5] + f) >>> 0;
  state[6] = (state[6] + g) >>> 0;
  state[7] = (state[7] + h) >>> 0;
}

class IncrementalSHA256 {
  constructor() {
    this.state = new Uint32Array([
      0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a,
      0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19
    ]);
    this.buffer = new Uint8Array(64);
    this.bufferLength = 0;
    this.totalLength = 0;
  }

  update(input) {
    const bytes = input instanceof Uint8Array ? input : new Uint8Array(input);
    this.totalLength += bytes.length;
    let offset = 0;

    if (this.bufferLength > 0) {
      const needed = 64 - this.bufferLength;
      const take = Math.min(needed, bytes.length);
      this.buffer.set(bytes.subarray(0, take), this.bufferLength);
      this.bufferLength += take;
      offset += take;
      if (this.bufferLength === 64) {
        transform(this.state, this.buffer, 0);
        this.bufferLength = 0;
      }
    }

    while (offset + 64 <= bytes.length) {
      transform(this.state, bytes, offset);
      offset += 64;
    }

    if (offset < bytes.length) {
      this.buffer.set(bytes.subarray(offset), 0);
      this.bufferLength = bytes.length - offset;
    }
  }

  hex() {
    const bitLength = this.totalLength * 8;
    const high = Math.floor(bitLength / 0x100000000);
    const low = bitLength >>> 0;

    this.buffer[this.bufferLength++] = 0x80;
    if (this.bufferLength > 56) {
      this.buffer.fill(0, this.bufferLength);
      transform(this.state, this.buffer, 0);
      this.bufferLength = 0;
    }
    this.buffer.fill(0, this.bufferLength, 56);
    this.buffer[56] = high >>> 24;
    this.buffer[57] = high >>> 16;
    this.buffer[58] = high >>> 8;
    this.buffer[59] = high;
    this.buffer[60] = low >>> 24;
    this.buffer[61] = low >>> 16;
    this.buffer[62] = low >>> 8;
    this.buffer[63] = low;
    transform(this.state, this.buffer, 0);

    let output = "";
    for (let i = 0; i < 8; i++) {
      output += this.state[i].toString(16).padStart(8, "0");
    }
    return output;
  }
}

self.onmessage = async (event) => {
  if (event.data?.type !== "hash") {
    return;
  }
  try {
    const { file, blockSize = 8 * 1024 * 1024 } = event.data;
    let wasmHasher = null;
    if (createWasmSHA256) {
      try {
        wasmHasher = await createWasmSHA256();
      } catch {
        wasmHasher = null;
      }
    }
    const fallbackHasher = wasmHasher ? null : new IncrementalSHA256();
    let lastProgressAt = 0;
    for (let offset = 0; offset < file.size; offset += blockSize) {
      const end = Math.min(offset + blockSize, file.size);
      const block = new Uint8Array(await file.slice(offset, end).arrayBuffer());
      if (wasmHasher) {
        wasmHasher.update(block);
      } else {
        fallbackHasher.update(block);
      }
      if (end === file.size || end - lastProgressAt >= 64 * 1024 * 1024) {
        self.postMessage({ type: "progress", loaded: end, total: file.size });
        lastProgressAt = end;
      }
    }
    self.postMessage({
      type: "done",
      hash: wasmHasher ? wasmHasher.digest() : fallbackHasher.hex(),
      engine: wasmHasher ? "wasm" : "js"
    });
  } catch (error) {
    self.postMessage({ type: "error", message: error?.message || String(error) });
  }
};
