# lumen 部署指南

面向内网部署：一台机器跑 `lumen-server`，同事电脑上放 `lumen.exe` 采集端。
**宝塔面板环境**的分步部署（systemd + 站点反代 + HTTPS + 备份）见 [DEPLOY-BAOTA.md](DEPLOY-BAOTA.md)。

服务端只有一个静态二进制（前端页面已内嵌），所有持久化数据集中在一个目录。
Linux 二进制为纯静态编译（CGO 关闭），可直接放进 distroless 容器。

## 1. 服务端

### 1.1 环境变量

| 变量          | 必填 | 默认值          | 说明                                                                 |
| ------------- | ---- | --------------- | -------------------------------------------------------------------- |
| `LUMEN_SECRET` | **是** | —               | 会话 token 签名密钥。生成：`openssl rand -hex 32`。更换后所有已登录会话失效 |
| `LUMEN_ADDR`  | 否   | `0.0.0.0:3000`  | HTTP 监听地址（也可用 `-addr` 覆盖）                                   |
| `LUMEN_DATA`  | 否   | `./data`        | 数据目录：SQLite（`lumen.db`）+ 图片 blob（`blobs/`）都在这里（纯密码模式，无外部依赖） |

认证为用户名 + 密码（argon2id），密码哈希存 SQLite；无 LDAP/OAuth 等外部依赖。

### 1.2 首次启动

```bash
# 预置管理员（唯一方式）
./lumen-server -seed-admin alice:'S3cret!'   # 建好用户打印角色后退出
LUMEN_SECRET=$(openssl rand -hex 32) ./lumen-server
```

`-seed-admin` 在 users 表为空时创建的用户自动获得 `admin` 角色；非空库则按普通用户创建。**系统没有自助注册入口**：空库必须先 `-seed-admin` 建出第一个管理员（第二条起服务要用同一个 `-data` / `LUMEN_DATA`），否则没有任何账号能登录。后续成员由管理员在「管理」页创建。
服务端启动日志横幅带构建版本，例如：

```
lumen-server v0.4.0 (1c593c2) listening on 0.0.0.0:3000 (data: ./data)
```

### 1.3 升级

三步，数据不动：

1. 停止旧进程；
2. 用新包里的 `lumen-server`（Linux 为 `lumen-server-linux`）覆盖旧二进制；
3. 用同样的 `LUMEN_SECRET` / `LUMEN_DATA` 重新启动。

数据库 schema 迁移在启动时自动执行，无需手工步骤；`LUMEN_DATA` 目录整体保留即完成数据持久化。

升级到含协作子系统（迁移 `0003`）的版本后，首次启动会自动建九张新表（项目、任务、评论、附件、关联、动态、取号），不需要手工步骤。换回旧二进制不会报错，旧版本只是看不到这些表。

迁移 `0004`（性能优化）只加两个索引（会话列表首页、图片引用）；会话很多的库首次启动建索引要等几秒，之后启动不再重复。这一版客户端上传前会调 `POST /api/blobs/exists` 批量探测，新旧客户端与服务端可以任意混部署（对面没有这个端点时自动回退逐个探测）。

### 1.4 前端说明

管理界面已内嵌进服务端二进制（`go:embed`）。构建顺序有要求：先
`cd web && bun run build`（产物落在 `internal/webdist/dist/`），再 `go build` 服务端。
`scripts/release.sh` 已按此顺序执行；仅 `go build` 而未构建 web 时嵌入的是占位页。
客户端（`cmd/lumen`）嵌的是同一份产物：发行包里的 `lumen.exe` 是桌面客户端，登录与全部业务都在它的窗口里完成（见 USAGE.md §4），**不需要为客户端在服务端开跨域**——界面到服务器的请求由客户端本机代理并带上设备凭据。服务器网页照旧可用。

## 2. Docker

镜像为多阶段构建：golang 编译静态二进制 → distroless `static-debian12:nonroot` 运行。

```bash
# 前置：先构建前端（Dockerfile 不装 bun，直接 COPY 仓库内已构建的 webdist）
cd web && bun install && bun run build && cd ..

docker build \
  --build-arg VERSION="$(git describe --tags --always)" \
  --build-arg COMMIT="$(git rev-parse --short HEAD)" \
  -t lumen-server .

# 预置管理员（复用同一个数据卷）
docker volume create lumen-data
docker run --rm -v lumen-data:/data lumen-server -seed-admin alice:'S3cret!'

# 启动服务
docker run -d --name lumen \
  -p 3000:3000 \
  -v lumen-data:/data \
  -e LUMEN_SECRET="$(openssl rand -hex 32)" \
  lumen-server
```

- 数据卷挂载在 `/data`（镜像内 `LUMEN_DATA=/data`、`LUMEN_ADDR=0.0.0.0:3000` 已默认）；
- 升级容器 = 拉新镜像重建容器，`lumen-data` 卷保留即可；
- 传 `--build-arg VERSION/COMMIT` 才能让日志横幅显示真实版本，缺省为 `dev (none)`。

## 3. 发行包与客户端分发

`scripts/release.sh` 产出两套包，各在自己的目录下（散件目录与 zip 内容一致，附 sha256 清单）：

| 目录 | 产物 | 内容 |
| --- | --- | --- |
| `dist-local/`<br>本地包 | `lumen-<版本>-win64-local.zip` | `lumen.exe`（客户端）、`lumen-server.exe`（Windows 服务端）、`defaults.json`、DEPLOY.md |
| `dist/`<br>服务器包 | `lumen-server-<版本>-linux64.zip` | `lumen-server-linux`、`Dockerfile`、DEPLOY.md |
| | `lumen-<版本>-win64.zip` | `lumen.exe`（客户端）、`defaults.json`、DEPLOY.md —— 发给同事的那一个 |

- **本地包**：一台 Windows 机器上就能跑通全流程（本机试用 / 演示）——先按 §1 起 `lumen-server.exe`，再双击 `lumen.exe`；`defaults.json` 已写本机 `http://127.0.0.1:3000`，登录页会直接预填。
- **服务器包**：Linux 服务端传服务器（§1.3 / [DEPLOY-BAOTA.md](DEPLOY-BAOTA.md)），客户端 zip 发同事；`defaults.json` 写团队服务器地址。两个包里的 `lumen.exe` 是同一次构建，区别只在随包的 `defaults.json`。
- **默认服务器地址 = `defaults.json`**（不再编进二进制）：换默认服务器直接改这个文件，不必重新编译。查找顺序：`LUMEN_DEFAULT_HOST` 环境变量 → 设备配置目录（`%APPDATA%\lumen`）的 `defaults.json` → exe 旁边的 `defaults.json`。`lumen install` 会把源目录旁的这份拷到安装目录（目标已存在则不覆盖，设备上改过的优先）。
- **校验**：`cd dist-local && sha256sum -c lumen-<版本>.sha256`（`dist/` 同理）。
- **版本号**：`git describe --tags --always --dirty`。工作树有未提交的改动时带 `-dirty` 后缀——这种包别当正式版发；同一版本号重跑会覆盖上一次的产物，别的版本的包不动。

给同事的流程（Windows）：

1. 把 `dist/lumen-<版本>-win64.zip` 发给同事，解出 `lumen.exe` 与 `defaults.json`（放同一目录）；
2. `lumen.exe --version` 核对版本与发布 commit；
3. 双击 `lumen.exe`，登录页已预填 `defaults.json` 里的服务器地址（不对就直接改这一栏），用账号密码登录（桌面客户端，见 USAGE.md §4）；**登录成功会自动拉起后台采集**（已登录时打开客户端也会）。命令行等价物是 `lumen login http://<服务器>:3000`（浏览器设备码授权）。token 存 OS 凭据管理器，不落明文文件；
4. `lumen install` —— 复制到稳定路径（`%LOCALAPPDATA%\lumen`，`defaults.json` 一并拷过去）+ 注册开机自启（登录自动拉起采集已由客户端负责；这一步让它在开机时就跑）。

客户端其他要点：

- 默认 **denylist**：所有仓库可上传，在仓库目录里跑 `lumen deny` 可屏蔽该仓库；`lumen allow` 恢复（配置存 `%AppData%\lumen\settings.json`）；
- `LUMEN_CONFIG_DIR` 可整体重定位客户端配置目录（一般不需要）；
- 排查用 `lumen status`（登录态 + watcher 运行状态）、`lumen upload <file>`（手动补传单个会话文件）。

## 4. 构建 release 包

```bash
bash scripts/release.sh                 # 门禁 + 打包 + 发行包全流程验收
bash scripts/release.sh --no-verify     # 只打包
bash scripts/release-verify.sh          # 只对已有的包重跑验收
```

依次执行：`go vet`（含 wails tag）+ `gofmt` + 全量测试 → web 前端构建 → 三个二进制编译（版本经
`-ldflags -X` 注入，版本号取 `git describe --tags --always --dirty`，commit 取短哈希）→ 打 zip + sha256
（本地包带 `build/defaults-local.json`，服务器包带 `build/defaults-server.json`，包内都叫 `defaults.json`）→
发行包验收（`scripts/release-verify.sh`）：解包、核对 sha256，用**包里的二进制**（不重新编译）把全部冒烟
脚本过一遍，再把 Linux 服务端在 WSL 里真跑起来、Windows 客户端 ↔ Linux 服务端走全流程。本机没有 WSL
时加 `--skip-linux`（汇总里标「未执行」）。
打包用到的 zip 工具按优先级自动选择：`zip` 命令 → Windows 自带 `System32\tar.exe`（bsdtar，`-a` 产出真 zip）→ PowerShell `Compress-Archive`，本机装有其一即可。
