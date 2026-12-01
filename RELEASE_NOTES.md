# FileDrop v1.1.0

跨平台整理与 Linux 支持版本。

## 主要变化

- 项目结构重组为 `cmd/`、`internal/app/`、`web/`、`assets/`。
- 新增 Linux x64 编译与运行支持。
- Windows 保留系统托盘、DPAPI 凭据加密和原生文件夹选择器。
- Linux 使用 AES-256-GCM 加密 C 登录凭据，并支持后台运行。
- Linux 无桌面环境时可通过 SSH 端口转发完成首次网页配置。
- 配置向导、在线主机列表和二次主机连接密码继续支持。
- 公开仓库不包含测试代码、打包脚本或多余导出图片。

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
