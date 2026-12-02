FileDrop Windows x64
====================

发布包只需要一个程序：

  FileDrop.exe

不需要 CMD、PowerShell 或安装程序。

拓扑：

  B 异网客户端 --(WebRTC DTLS 文件正文)--> A 主机
          \--(少量地址信令)--> C 云服务器

一、首次启动 C

1. 将 FileDrop.exe 复制到 C 的单独目录。
2. 双击 FileDrop.exe。
3. 浏览器自动打开中文配置页面。
4. 选择“C · 公网信令端”。
5. 设置统一访问密码，至少 8 位。
6. 腾讯云安全组放行 TCP 7066。
7. 需要 TURN 兜底时勾选选项并填写公网 IPv4，同时放行：
   - TCP/UDP 3478
   - UDP 50000-50100
8. 提交后配置页面关闭，程序进入 Windows 系统托盘。

二、首次启动 A

1. 将同一个 FileDrop.exe 复制到 A 的单独目录。
2. 双击 FileDrop.exe。
3. 选择“A · 接收主机”。
4. 填写一个便于识别的主机名称。
5. 从 C 本机页面复制一次性 A 接入 Key 或完整接入链接。
6. 输入 C 地址并粘贴 Key；完整链接已包含 Key 时可留空。
7. 在“A 文件保存位置”中选择磁盘文件夹。
8. 设置 A 本地管理密码和单独的主机连接密码。
9. 提交后程序进入系统托盘，并打开 A 管理页面。

A 的文件保存在首次配置中选择的文件夹；未选择时使用 FileDrop.exe 同目录 data。

Key 成功使用一次后，C 会立即生成新的 Key。A 使用 C 签发的设备 Token
继续连接，不需要保存 C 登录密码。

三、B 异网副机

1. 用最新版 Edge 或 Chrome 打开 C 的主地址，例如 http://1.2.3.4:7066/。
2. 输入统一访问密码。
3. 登录后会列出当前在线的 A 主机，不需要手动添加 room 参数。
4. 点击要连接的主机，再输入该主机的连接密码。
5. P2P 直连成功后上传或读取文件；B 没有删除权限。

托盘操作：

- 双击或右键托盘中的 FileDrop 图标。
- 可以打开管理页面、打开数据目录或退出程序。
- 以后再次双击 FileDrop.exe 会直接启动托盘；若服务已运行，只会打开现有页面。

密码与加密：

- 密码使用 PBKDF2-SHA256 哈希保存，不保存明文。
- C 登录密码、A 接入 Key、A 本地密码和 A 主机连接密码相互独立。
- 浏览器登录 Cookie 为 HttpOnly 和 SameSite=Strict。
- 连续输错 5 次会暂时锁定登录。
- 文件正文通过 WebRTC DataChannel DTLS 加密。
- 新版 A 不保存 C 登录密码，只保存注册后签发的设备 Token。
- 按需求未强制 HTTPS，因此网页和登录请求本身仍可通过 HTTP 访问。

配置文件：

  FileDrop.exe
  filedrop-config.json
  data\
  data-signal\

不要删除 A 选择的保存文件夹，否则会丢失已接收文件和续传状态。
要重新进行首次配置，请退出程序，并删除 filedrop-config.json、data\.auth.json、
所选保存目录\.auth.json、data-signal\.auth.json。

端口汇总：

  C TCP 7066                 登录、信令和异地页面
  C TCP/UDP 3478             TURN 可选
  C UDP 50000-50100          TURN 中继端口范围，可选
  A 无需公网入站端口
  B 无需安装程序
