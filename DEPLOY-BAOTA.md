# lumen 服务端部署指南（宝塔面板）

面向「Linux 服务器 + 宝塔面板」的部署：**lumen-server 是单个静态 Linux 二进制**（前端已内嵌，
无任何运行时依赖），用 systemd 常驻 + 宝塔站点反向代理 + HTTPS 对外服务。

通用部署方式（裸 systemd / Docker / Windows）见 `DEPLOY.md`；本文只讲宝塔环境的落地步骤，
按顺序执行即可。

---

## 0. 前置条件

| 项 | 要求 |
|---|---|
| 服务器 | Linux（宝塔面板 7.x+），能被同事的电脑访问到 |
| 宝塔 | Nginx 已安装（网站 → 反向代理要用） |
| 域名 | 强烈建议一个专属子域名（如 `lumen.example.com`），用于 HTTPS；纯 IP 直连没有 TLS，密码和设备令牌都是明文传输 |
| 本机构建环境 | Git Bash + Go + bun（跑 `scripts/release.sh`，见下一步） |

## 1. 本地构建发行包（必做，别用旧包）

⚠️ **`dist/` 里已有的 zip 是旧版本**（不含脱敏 JSON 修复、前端退出按钮、skill/MCP 分享 S1）。
部署前先在本地仓库重新构建：

```bash
cd lumen
export PATH="$PATH:/c/Program Files/Go/bin:$HOME/.bun/bin"
bash scripts/release.sh
```

脚本会跑全量测试 → 构建前端 → 交叉编译 → 在 `dist/` 产出，随后自动做一遍发行包验收（解包核对
sha256，用包里的二进制跑全部冒烟，并把 Linux 服务端在本机 WSL 里真跑一遍全流程；没有 WSL 的机器加
`--skip-linux`，只打包加 `--no-verify`）：

```
lumen-server-<版本>-linux64.zip      ← 本文档要用的（内含 lumen-server-linux + Dockerfile + DEPLOY.md）
lumen-<版本>-win64.zip               ← 同事的 Windows 客户端
lumen-<版本>.sha256
```

（本机自己试用走另一套 `dist-local/`：Windows 客户端 + Windows 服务端，见 DEPLOY.md §3。）
版本号带 `-dirty` 后缀 = 工作树有未提交的改动，这种包别当正式版部署。

记下 `<版本>`（git describe，形如 `ce756ea`），后面路径会用。

## 2. 上传与目录布局

用宝塔的**文件**管理上传 `lumen-server-<版本>-linux64.zip` 到服务器，解压并布置成：

```
/www/lumen/
├── lumen-server-linux        # 服务端二进制（zip 里解出）
├── data/                     # LUMEN_DATA：SQLite + 图片 blob + transcript 落盘，整个目录就是全部数据
└── (可选) env                # 环境变量文件，见下
```

宝塔文件管理可以直接在线解压 zip；随后给二进制加执行权限（宝塔文件管理的「权限」按钮，
或 SSH）：

```bash
chmod +x /www/lumen/lumen-server-linux
mkdir -p /www/lumen/data
```

## 3. 初始化管理员（要在公网可访问之前做）

系统**没有自助注册入口**：空库必须先 `-seed-admin` 建出第一个管理员，否则谁都登不进来。
所以顺序必须是：先预置管理员，再开放访问。`-seed-admin` 只建号、打印角色后退出；正式起服务
要用同一个数据目录（`LUMEN_DATA`）。

```bash
cd /www/lumen
# 生成会话签名密钥（妥善保存，更换后所有已登录会话失效）
openssl rand -hex 32
# 预置管理员（users 表为空时建出来的才是 admin；会打印角色后退出）
LUMEN_SECRET=<上一步生成的密钥> ./lumen-server-linux -seed-admin admin:'一个强密码'
```

## 4. systemd 常驻服务

`/etc/systemd/system/lumen.service`：

```ini
[Unit]
Description=lumen session observer server
After=network.target

[Service]
Type=simple
WorkingDirectory=/www/lumen
# 只监听回环：外部流量一律走宝塔 Nginx 反代，3000 端口不暴露公网
Environment=LUMEN_ADDR=127.0.0.1:3000
Environment=LUMEN_DATA=/www/lumen/data
Environment=LUMEN_SECRET=<第 3 步生成的 64 位十六进制密钥>
ExecStart=/www/lumen/lumen-server-linux
Restart=always
RestartSec=5
# 进程以 root 跑最省事；如需降权，把 /www/lumen 属主改为专用用户并加 User= 即可

[Install]
WantedBy=multi-user.target
```

启动并设开机自启：

```bash
systemctl daemon-reload
systemctl enable --now lumen
systemctl status lumen          # 应为 active (running)
journalctl -u lumen -f          # 看日志；启动横幅形如
                                # lumen-server v<版本> (<commit>) listening on 127.0.0.1:3000
```

> 备选：如果更习惯在面板里管理，装宝塔的**进程守护管理器**（Supervisor）插件，添加一个
> 守护进程：命令 `/www/lumen/lumen-server-linux`、目录 `/www/lumen`、环境变量同上。二选一即可，
> 不要两个同时管同一个进程。

## 5. 宝塔站点 + 反向代理

1. 宝塔 → **网站** → 添加站点：域名填 `lumen.example.com`，PHP 版本选「纯静态」，不建数据库。
2. 进入该站点 → **反向代理** → 添加反向代理：
   - 目标 URL：`http://127.0.0.1:3000`
   - 发送域名：`$host`
3. **关键一步——放开上传体积上限**。lumen 的会话上传是 multipart（含图片 blob），
   服务端单次上限 128MB；Nginx 默认 1MB、宝塔全局默认 50MB，不调大会话直接 413。
   在站点的**配置文件**里 `server { }` 块内加：

```nginx
    client_max_body_size 200m;      # 覆盖 ingest 的 128MB 上限 + 余量
```

   如果是通过「反向代理」功能生成的配置，把下面两行也加进该 `location ^~ /`（大文件在慢
   链路上传需要更宽的超时；默认 60s 会掐断 23MB 级别的会话上传）：

```nginx
        proxy_read_timeout   300s;
        proxy_send_timeout   300s;
```

4. 保存并重载 Nginx（宝塔会提示）。

> lumen 是纯 REST + SPA，不用 WebSocket，反代无需任何特殊头配置。

## 6. HTTPS（强烈建议）

站点 → **SSL** → Let's Encrypt 申请证书 → 开启「强制 HTTPS」。

lumen 的网页登录（cookie 会话）和客户端设备授权都走这个域名，明文 HTTP 等于把密码和
设备令牌裸奔。用了 HTTPS 后客户端一律连 `https://lumen.example.com`。

## 7. 防火墙 / 安全组

- 宝塔**安全**页和云厂商安全组：只需放行 **80 / 443**。
- **不要**放行 3000——后端已绑定 `127.0.0.1`，公网本就摸不到。

## 8. 部署验证

```bash
# 服务器本机
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:3000/     # 200
# 外部（走域名 + TLS）
curl -s -o /dev/null -w "%{http_code}\n" https://lumen.example.com/ # 200
# 登录接口冒烟（应返回 JSON，含 token 与 user）
curl -s -X POST https://lumen.example.com/api/auth/password/login \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"<你的管理员密码>"}'
```

浏览器打开 `https://lumen.example.com`：用管理员登录 → 管理页建同事的账号（成员角色）→
「权限矩阵」里按人勾仓库（默认不可见，分配后才可见）。

## 9. 客户端接入（同事电脑）

1. 把本地 `dist/lumen-<版本>-win64.zip` 发给同事，解压得到 `lumen.exe` 与 `defaults.json`（放同一目录）。
   包里的 `defaults.json` 已写团队服务器地址；要改默认登录目标就编辑它，不必重装。
2. 双击 `lumen.exe`，登录页已预填 `defaults.json` 里的地址（不对可直接改这一栏），用 admin 建好的账号
   登录（或命令行 `lumen login https://lumen.example.com`，浏览器设备码授权）→ token 存入系统凭据管理器。
3. `lumen install`：复制到稳定路径（`defaults.json` 一并拷过去）+ 注册开机自启 + 立即拉起后台采集。

> **分享 S1 提醒**：当前版本客户端默认把本机 skill / MCP 的**元数据**（名称/描述/指纹，
> 无内容、无密钥）上报到服务端。如不想要，`lumen share off` 一条命令关掉。

## 10. 升级

数据在 `LUMEN_DATA` 里，升级只换二进制，数据库 schema 迁移启动时自动跑：

```bash
systemctl stop lumen
# 上传新 zip，解压覆盖 /www/lumen/lumen-server-linux（LUMEN_SECRET、LUMEN_DATA 不变）
chmod +x /www/lumen/lumen-server-linux
systemctl start lumen
journalctl -u lumen -n 5     # 新版本横幅 + listening
```

同事侧升级 = 覆盖 `lumen.exe`（watcher 有单实例锁，先让进程退出再覆盖）。

## 11. 备份

`/www/lumen/data` 整个目录就是全部数据（`lumen.db` + `blobs/` + transcripts）。注意
SQLite 以 WAL 模式运行，**服务运行中直接复制 db 文件可能不一致**，用宝塔**计划任务**
做每日备份，任务脚本里先停服再打包（停机窗口秒级）：

```bash
systemctl stop lumen
tar czf /www/backup/lumen-$(date +%F).tar.gz -C /www/lumen data
systemctl start lumen
find /www/backup -name 'lumen-*.tar.gz' -mtime +14 -delete   # 保留 14 天
```

## 常见问题

| 现象 | 原因 / 处理 |
|---|---|
| 大会话上传 413 | 第 5 步的 `client_max_body_size` 没加或没重载 Nginx |
| 大会话上传中途断开 | `proxy_read_timeout` / `proxy_send_timeout` 未放宽 |
| 502 Bad Gateway | `systemctl status lumen` 看进程；多半是 LUMEN_SECRET 没配（服务启动即退出）或端口/地址不符 |
| 登录报会话失效 | `LUMEN_SECRET` 换过——所有旧会话作废是预期行为，重新登录即可 |
| 所有人都登不进且没有 admin | 先停服务并备份数据目录；若还有已知密码的账号，用 sqlite3 把该账号提升为 admin（`UPDATE users SET role='admin' WHERE username='…';`）再登录改密码。**不要删全部用户**——会级联清掉会话与 ACL；`-seed-admin` 在非空库只会建出普通成员 |
| 客户端 `lumen login` 后角色是 member 看不到东西 | 正常：ACL 默认不可见，admin 在权限矩阵里分配仓库后才可见；自己上传的永远自己可见 |
| 卸载 | `systemctl disable --now lumen`，删 `/www/lumen` 和 unit 文件；宝塔里删站点 |
