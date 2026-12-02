# FileDrop v1.1.1

跨平台稳定性与目录整理修复版本。

## 主要变化

- FileDrop 内部状态统一迁移到运行目录下的 `filedrop-data`。
- 用户选择的文件保存目录只保留最终接收文件。
- 自动迁移旧版本 `.uploads`、`.auth.json`、`.file-index.json`、`.room-id` 和 `.logs`。
- 配置页改用应用内文件夹浏览器，不再依赖系统原生文件夹对话框。
- 文件夹浏览器支持磁盘/目录浏览、上一级、新建文件夹和选择当前目录。
- 修复文件夹选择按钮无响应的问题。
- C 本机页面生成一次性 A 接入 Key，使用成功后立即刷新。
- A 使用设备 Token 连接信令，不再保存或输入 C 管理密码。
- A 管理页只监听 `127.0.0.1`，因此不再要求 A 本地管理密码。
- 登录会话失效时立即返回登录页，不再反复刷新主机列表。
- Windows 和 Linux 使用相同的目录浏览实现。

## 下载

| 平台 | 文件 | 启动 |
| --- | --- | --- |
| Windows x64 | `FileDrop-Windows-x64.zip` | 双击 `FileDrop.exe` |
| Linux x64 | `FileDrop-linux-amd64.tar.gz` | `./FileDrop` |

## Linux 首次配置

```bash
tar -xzf FileDrop-linux-amd64.tar.gz
chmod +x FileDrop
./FileDrop
```

首次运行监听 `http://127.0.0.1:7066/`。远程服务器可使用以下命令将配置页面转发到本机：

```bash
ssh -L 7066:127.0.0.1:7066 user@server
```

## 说明

默认端口为 TCP `7066`。本版本按需求不强制 HTTPS；WebRTC 文件正文仍使用 DTLS 加密。
