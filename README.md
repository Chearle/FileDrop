<div align="center">

[![FileDrop banner](assets/readme-banner.svg)](https://github.com/Chearle/FileDrop/releases/latest)

### 跨网、安全、可续传的 P2P 文件直达工具

**A 接收 · B 发送 · C 只交换地址**

[![Release](https://img.shields.io/github/v/release/Chearle/FileDrop?style=flat-square&label=release)](https://github.com/Chearle/FileDrop/releases/latest)
[![License](https://img.shields.io/github/license/Chearle/FileDrop?style=flat-square)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-Windows%20%7C%20Linux-246B4B?style=flat-square)](#系统要求)
[![Go](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat-square&logo=go)](go.mod)
[![WebRTC](https://img.shields.io/badge/WebRTC-DTLS-246B4B?style=flat-square)](https://webrtc.org/)
[![Port](https://img.shields.io/badge/port-7066-E56C3D?style=flat-square)](#端口)

[**下载最新版**](https://github.com/Chearle/FileDrop/releases/latest) · [功能特性](#功能特性) · [快速开始](#快速开始) · [安全说明](#安全说明) · [常见问题](#常见问题)

</div>

---

## 项目简介

FileDrop 是一套面向**单个大文件、异网传输**的轻量 P2P 文件接收工具。

公网服务器 **C** 只负责交换 WebRTC 地址和转发极少量的 SDP 信令；文件正文由发送端 **B** 直接传到接收端 **A**。因此，即使是带宽有限的云服务器，也不会成为大文件传输的瓶颈。

发布版是单个平台可执行文件。Windows 首次双击 `FileDrop.exe` 会打开中文配置向导，随后在系统托盘运行；Linux 首次运行会启动本地配置向导，完成后在后台运行。

A 不再输入 C 的管理密码。C 本机管理页面生成一次性 A 接入 Key，A 使用后立即换取长期设备 Token；Key 随即刷新，不能重复使用。

## 为什么选择 FileDrop

| 传统中转 | FileDrop |
| --- | --- |
| 文件正文经过服务器，占用全部上行和下行带宽 | 文件正文走 P2P，不占 C 的常规带宽 |
| 公网带宽小，速度上限明显 | 直连速度取决于 A/B 之间的网络 |
| 服务重启后必须从头上传 | 服务端位图持久化，支持断点续传 |
| 只能手工发送房间链接 | 登录 C 后直接查看在线 A 主机列表 |
| 通常只有网站登录密码 | C 登录密码与 A 主机连接密码相互独立 |

## 架构

```mermaid
flowchart LR
    B["B · 异网副机<br/>Edge / Chrome / Firefox"]
    A["A · 接收主机<br/>Windows + FileDrop.exe"]
    C["C · 公网信令端<br/>在线主机发现 / SDP"]

    B -->|"登录、信令与主机列表<br/>几 KB 级请求"| C
    A -->|"在线心跳与 Offer 长轮询"| C
    B ==>|"WebRTC DataChannel · DTLS<br/>文件正文 P2P 直传"| A
    C -.->|"可选 TURN 兜底<br/>仅直连失败时使用"| A
    C -.->|"可选 TURN 兜底<br/>受 C 带宽限制"| B

    style A fill:#dff4e4,stroke:#246b4b,stroke-width:2px
    style B fill:#fff1e8,stroke:#e56c3d,stroke-width:2px
    style C fill:#17211c,stroke:#17211c,color:#ffffff
```

| 角色 | 作用 | 需要公网 IP | 需要安装 |
| --- | --- | :---: | :---: |
| **A 主机** | 接收、校验、保存文件；提供文件列表 | 否 | 是 |
| **B 副机** | 上传与读取文件 | 否 | 否 |
| **C 信令端** | 主机发现、连接地址交换、可选 TURN | 是 | 是 |

> C 正常情况下只处理登录、在线状态和 WebRTC SDP，不转发文件内容。

## 功能特性

- **P2P 直传** — 文件正文通过 WebRTC DataChannel 传输，使用 DTLS 加密。
- **在线主机发现** — B 登录 C 后直接看到在线 A 主机，无需手工填写 `room`。
- **两层访问密码** — C 登录密码用于进入网页；连接 A 时还需输入独立的主机连接密码。
- **大文件分片** — P2P 后端每片 1 MiB，线路消息 128 KiB，避免整文件内存占用。
- **6 路并发** — 同时使用 6 个 DataChannel 上传分片，降低高延迟网络等待。
- **实时速率** — 上传任务显示当前传输速度、预计剩余时间和完成后的平均速度。
- **断点续传** — A 持久化分片位图，浏览器或服务重启后继续缺失部分。
- **WebAssembly SHA-256** — 使用 WebAssembly 加速整文件哈希计算，A 已有相同文件时直接秒传。
- **刷新自动重连** — B 刷新同一标签页后自动恢复所选 A、连接和任务进度。
- **安全恢复文件** — 浏览器不允许保留本地文件句柄时，重新选择同一文件即可从 A 已保存分片继续。
- **退出登录** — C 页面右上角可主动注销登录会话。
- **暂停与取消** — 单个上传任务可暂停、继续或取消，已传分片保留用于续传。
- **配置页自动退出** — 未完成配置时关闭浏览器，后台配置进程会在数秒后自动结束。
- **完整校验** — 上传完成后 A 重新计算整文件 SHA-256，不匹配则重置分片状态。
- **大文件直下** — HTTPS/本机环境通过 Service Worker 直接流式下载；其他环境回退到文件系统、OPFS 或兼容下载。
- **下载任务面板** — B 端显示读取进度、速度和取消按钮；无数据或断线时自动清理。
- **只上传与读取** — 浏览器端没有删除 A 文件的接口。
- **自定义保存位置** — A 首次配置时可选择任意本地文件夹。
- **Windows 系统托盘** — 无命令窗口，托盘菜单可打开页面、数据目录、重新配置或退出。
- **单文件部署** — Windows 为单个 EXE，Linux 为单个可执行文件。

## 快速开始

### 1. 下载

前往 [Releases](https://github.com/Chearle/FileDrop/releases/latest) 下载：

| 平台 | 发布文件 | 启动方式 |
| --- | --- | --- |
| Windows x64 | `FileDrop-Windows-x64.zip` | 双击 `FileDrop.exe` |
| Linux x64 | `FileDrop-linux-amd64.tar.gz` | `./FileDrop` |

### 2. 配置 C 信令端（Windows）

1. 将 `FileDrop.exe` 放到 C 的独立目录并双击。
2. 浏览器自动打开中文配置向导。
3. 选择 **C · 公网信令端**。
4. 设置 C 登录密码。
5. 需要 TURN 兜底时填写 C 公网 IPv4。
6. 提交后程序进入系统托盘。

C 的主访问地址为：

```text
http://C公网IP:7066/
```

### 3. 配置 A 接收主机

1. 将同一个 `FileDrop.exe` 放到 A 并双击。
2. 选择 **A · 接收主机**。
3. 填写 A 主机显示名称。
4. 从 C 本机管理页面复制一次性 A 接入 Key 或完整接入链接。
5. 输入 C 地址并粘贴 Key；完整链接已包含 Key 时可留空。
6. 选择 A 的文件保存文件夹。
7. 设置单独的主机连接密码。A 管理页只监听本机，不需要密码。
8. 提交后程序进入系统托盘。

### Linux 配置

```bash
tar -xzf FileDrop-linux-amd64.tar.gz
chmod +x FileDrop
./FileDrop
```

首次运行会启动配置服务并尝试打开浏览器。没有桌面环境时会输出：

```text
首次配置地址：http://127.0.0.1:7066/
```

远程 Linux 服务器可以临时使用 SSH 端口转发：

```bash
ssh -L 7066:127.0.0.1:7066 user@server
```

然后在本机浏览器打开 `http://127.0.0.1:7066/` 完成配置。配置完成后程序会脱离终端在后台运行，日志位于所选数据目录的 `.logs/filedrop.log`。

Linux 使用 `xdg-open` 打开浏览器；如果有 `zenity`，配置向导可以使用系统文件夹选择器，否则直接填写路径即可。

### B 发起连接

1. 用最新版 Edge、Chrome 或 Firefox 打开 C 的主访问地址。
2. 输入 C 登录密码。
3. 在“可连接主机”列表中选择 A。
4. 输入 A 主机连接密码。
5. P2P 直连成功后即可上传或读取文件。

## 使用示意图

```text
┌──────────────────────────── B 浏览器 ────────────────────────────┐
│ 1. 登录 C            2. 选择在线 A 主机        3. 输入连接密码       │
└───────────────┬───────────────────┬──────────────────────┬────────┘
                │ 少量信令           │ WebRTC 文件直传       │
                ▼                   ▼                      │
┌──────────── C 信令服务器 ────────────┐     ┌──────────── A 接收端 ────────────┐
│ 主机发现 · SDP 转发 · 可选 TURN      │     │ 校验 · 断点位图 · 固定保存目录    │
└──────────────────────────────────────┘     └─────────────────────────────────┘
```

## 系统要求

| 组件 | 要求 |
| --- | --- |
| A / C 操作系统 | Windows 10/11 x64 或主流 Linux x64 |
| B 浏览器 | 最新版 Microsoft Edge、Google Chrome 或 Mozilla Firefox |
| 构建源码 | Go 1.24+ |
| 默认端口 | TCP `7066` |

## 端口

| 端口 | 协议 | 用途 | 必需 |
| --- | --- | --- | :---: |
| `7066` | TCP | C 网页、登录、在线主机发现、WebRTC 信令 | 是 |
| `3478` | TCP / UDP | 可选 TURN 服务 | 否 |
| `50000-50100` | UDP | 可选 TURN 中继端口范围 | 否 |

## 安全说明

### 已实现

- C 登录密码使用 **PBKDF2-SHA256** 哈希保存，不保存明文。
- C 的 A 接入 Key 只允许一次成功注册，使用后立即刷新。
- A 保存 C 签发的随机设备 Token，不保存 C 管理密码。
- A 管理页只监听 `127.0.0.1`，无需本地管理密码。
- A 主机连接密码单独哈希保存。
- 登录会话使用 `HttpOnly` 和 `SameSite=Strict` Cookie。
- 连续输错密码 5 次会暂时锁定登录。
- Windows 旧版 C 登录凭据仍兼容 DPAPI；新版 A 默认不再保存 C 密码。
- Linux 的兼容凭据使用本地 AES-256-GCM 密钥，密钥文件权限为 `0600`。
- 文件正文通过 **WebRTC DTLS** 加密。
- A 在验证连接密码前不会处理文件列表、上传或下载请求。

### 需要了解

本项目按需求**不强制 HTTPS**。文件正文仍然加密，但纯 HTTP 页面和登录请求可能遭受中间人攻击。公网长期使用建议配置域名 HTTPS 或 Cloudflare Tunnel。

C 能够看到在线主机名称、连接元数据和 WebRTC 信令，但不会接收正常的文件正文。只有 NAT 直连失败且启用 TURN 时，文件加密流量才会经过 C。

## 数据与配置

FileDrop 将**接收文件**和**内部运行状态**分开保存：

```text
运行目录/
├─ FileDrop.exe
├─ filedrop-config.json
└─ filedrop-data/           # 运行状态，不放在文件保存目录
   ├─ .uploads/
   ├─ .logs/
   ├─ .file-index.json
   ├─ .auth.json
   └─ .room-id

用户选择的文件保存目录/
└─ 已完成的接收文件        # 只存放最终文件
```

旧版本遗留在文件目录中的 FileDrop 内部状态会在启动时自动迁移到 `filedrop-data`。云同步目录中的 `.stfolder` 等第三方文件不会被处理。

Linux 的本地凭据密钥保存在运行状态目录的 `.filedrop-secret.key`。

### 重新配置

右键 Windows 托盘中的 FileDrop 图标，选择 **重新配置**。已接收文件不会被删除，也不会自动迁移到新目录。

### 忘记或冲突的密码

新版配置向导会在 `.auth.json` 已存在时显示准确路径，并提供 **清除旧密码并重新设置** 按钮。该操作不会删除文件。

## 从源码构建

```powershell
git clone https://github.com/Chearle/FileDrop.git
cd FileDrop
```

Windows：

```powershell
go build -trimpath -ldflags="-s -w -H windowsgui" -o FileDrop.exe ./cmd/filedrop
```

Linux：

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 \
  go build -trimpath -ldflags="-s -w" -o FileDrop ./cmd/filedrop
```

## 项目结构

```text
.
├─ cmd/filedrop/           # 程序入口与 Windows 图标资源
├─ internal/app/           # HTTP、WebRTC、认证、续传与平台适配
│  ├─ platform_windows.go  # 托盘、DPAPI、文件夹选择
│  └─ platform_linux.go    # Linux 后台运行与 AES 凭据
├─ web/                    # 内嵌中文网页与前端传输逻辑
├─ assets/                 # 图标与 README 横幅
└─ packaging/              # 发布说明
```

## 常见问题

<details>
<summary><strong>A 在线，但 B 的列表里没有主机</strong></summary>

- 确认 A 和 B 连接的是同一台 C。
- 从 C 本机管理页面复制最新的一次性 A 接入 Key。
- 接入 Key 使用后会立即刷新，旧 Key 不能重复使用。
- 在 B 页面刷新在线主机列表。
- 检查 C 的 TCP `7066` 是否可从公网访问。

</details>

<details>
<summary><strong>输入主机连接密码后提示错误</strong></summary>

主机连接密码是 A 单独设置的第二个密码，不是 C 的登录密码。右键 A 托盘图标，选择“重新配置”可以重置。

</details>

<details>
<summary><strong>提示 .auth.json 已存在，但找不到文件</strong></summary>

它位于 A 上次选择的保存目录中，可能不在 EXE 所在目录。新版配置页会显示准确路径，并提供一键清除及重新设置按钮。

</details>

<details>
<summary><strong>断点续传如何工作？</strong></summary>

A 将为每个未完成任务保存 `.part` 数据、`.mask` 分片位图和 `.json` 清单。B 重新选择同一文件并计算出相同 SHA-256 后，会从缺失分片继续。

</details>

<details>
<summary><strong>为什么 C 只有 3 Mbps 也能快速传大文件？</strong></summary>

正常传输只经过 C 的少量 WebRTC 信令，文件正文由 B 直接发送给 A。只有 NAT 直连失败且启用 TURN 时，文件才经过 C，此时速度受 C 的带宽限制。

</details>

## 贡献

欢迎提交 Issue 或 Pull Request：

- [报告问题](https://github.com/Chearle/FileDrop/issues)
- [查看源码](https://github.com/Chearle/FileDrop)
- [参与改进](https://github.com/Chearle/FileDrop/pulls)

## License

[MIT License](LICENSE) © 2026 Chearle

第三方组件许可见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

<div align="center">

**如果 FileDrop 对你有帮助，欢迎点一个 Star ⭐**

</div>
