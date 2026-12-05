# lumen 使用指南

> **lumen 是什么**：agent 无关的团队协作底座——**git 管资源，服务端管任务与会话，设备端管落地与采集；agent 是可替换的执行器**。
> 团队在网页上管理项目与任务，成员在本机用自己的账号、自己选的 agent（Claude Code / Codex / ZCode / Cursor /……共 25 家）干活；lumen 负责把会话采上来、把团队资源装下去、并给 agent 一套 MCP 工具直接操作看板。
>
> 服务端的部署（二进制、Docker、宝塔）见 [DEPLOY.md](DEPLOY.md)；本文只讲**用**。
> 想了解设计取舍与架构，看 `docs/superpowers/` 下的设计文档。

---

## 目录

1. [核心概念](#1-核心概念)
2. [角色与准备](#2-角色与准备)
3. [成员快速开始](#3-成员快速开始)
4. [网页：项目与任务](#4-网页项目与任务)
5. [agent 参与任务的三条路](#5-agent-参与任务的三条路)
6. [团队仓库对账（lumen sync）](#6-团队仓库对账lumen-sync)
7. [hook 会话采集（lumen hooks）](#7-hook-会话采集lumen-hooks)
8. [lumen mcp（agent 的看板工具）](#8-lumen-mcpagent-的看板工具)
9. [skill / MCP 分享与密钥](#9-skill--mcp-分享与密钥)
10. [本机控制台（lumen ui）](#10-本机控制台lumen-ui)
11. [CLI 参考](#11-cli-参考)
12. [配置与环境变量](#12-配置与环境变量)
13. [常见问题](#13-常见问题)

---

## 1. 核心概念

| 概念 | 含义 |
|---|---|
| **自带 agent** | agent 跑在成员本机、用成员的账号。平台不决定用哪家——评测任何功能先问一句「lumen 没适配的 agent 还能不能用」。 |
| **能力分级** | 每家 agent 按适配深度分四级：**0 级**（零适配）就能用项目/任务/看板/评论/动态与简报粘贴；**1 级**资源落到它的目录与格式；**2 级**会话可观测（有解析器）；**3 级**无人值守驱动（后期）。横切能力是 **MCP**：只要 agent 支持 MCP 协议，lumen 为它写零行代码。 |
| **三份真相** | git 仓库管资源与资料（团队仓库 + 项目仓库）；服务端管任务、会话、舰队状态；成员本机的守护进程把资源落到各 agent、把会话采上来。 |
| **任务闭环不依赖驱动** | 看板、任务、评论、交付物、动态在**零适配**下可用；「点卡片开跑」类的驱动只是后期加速器。 |
| **可见性默认收紧** | 会话默认只有上传者本人、repo ACL 名单与站点 admin 可见；任务对项目成员可见；「会话关联到任务」**不扩大**可见范围——「关联即视为成员同意」是项目级可开启的选项（默认关）。 |

## 2. 角色与准备

| 角色 | 要做什么 |
|---|---|
| **管理员**（第一个注册的用户自动成为 admin，也可 `-seed-admin user:pass` 预置） | 部署服务端（见 DEPLOY.md）；在网页「管理」里建成员账号、按仓库逐人分配 ACL（admin 矩阵）；需要时在 `/admin` 给成员补仓库可见性 |
| **成员** | 拿到服务端地址与账号后：下载 `lumen.exe`（Windows）→ `lumen login` → `lumen install`（开机自启）→ 浏览器打开服务端用网页 |

服务端一侧没有本指南之外的步骤；升级会自动执行数据库迁移，无需手工操作。

### 2.1 管理后台

admin 登录后的「管理」页有两个 tab：**用户**（创建成员、改角色、重置密码、删除——最后一个 admin 不允许被降级或删除）与**权限矩阵**（逐人 × 逐仓库勾选会话可见性；admin 不需要 ACL，矩阵只管普通成员）。

![管理后台 · 用户](docs/images/usage-admin-users.png)

![管理后台 · 权限矩阵](docs/images/usage-admin-acl.png)

## 3. 成员快速开始

```bash
# 1) 登录（设备码流程，会打开浏览器授权）
lumen login http://<服务端地址>:3000

# 2) 查看状态（登录态、watcher 是否在跑）
lumen status

# 3) 安装为开机自启的守护进程（采集 + 分享循环 + 对账 + hook drain 常驻）
lumen install
```

装好后守护进程每 10 秒扫一次本机会话（`~/.codex/sessions`、`~/.claude/projects`、`~/.zcode/cli/db/db.sqlite`），脱敏后上传。**哪些仓库会上传默认是 denylist**：显式 `lumen deny` 过的目录不上传，其余都上；想反过来用白名单模式见 §10 的 `allow`。

只想手动传一个会话文件：`lumen upload <会话文件路径>`。

登录后第一眼是**会话仪表盘**（会话数 / Tokens / 费用 / Top 模型 + 每日 tokens 柱图 + 按仓库过滤的会话列表）：

![会话仪表盘](docs/images/usage-dashboard.png)

## 4. 网页：项目与任务

浏览器打开服务端地址即是完整界面（与将来的桌面壳同一份）。顶部导航：**会话 / 项目 / 共享 / 设备 / 管理**（管理仅 admin 可见）。

### 4.1 项目

「项目」页 → **+ 新建项目**（名称必填，描述/目标选填）。项目是共享上下文：成员、仓库、任务都在它下面。

![项目列表](docs/images/usage-projects.png)

**项目工作台**（点进项目）分三个 tab，管理员另有「配置」：

![项目工作台 · 看板](docs/images/usage-project-kanban.png)

| tab | 内容 |
|---|---|
| **计划** | 看板（四列拖换、列头「+」快建）与表格（全字段列：状态/处理人/优先级/标签/附件数/开始与截止日期/创建与更新时间，底部「+」快建，多选批量回收）；点行或卡片打开**任务抽屉**（字段就地编辑、附件、动态、评论，不跳页，保留完整详情页链接）；工具栏筛选 + 标题搜索；回收站 |
| **动态** | 只读时间线：全部 / 与我有关（我负责或我创建的任务），15 秒自动刷新 |
| **配置**（管理员） | 改名称/描述/目标；**关联即同意**开关（语义原样写在开关旁，见 4.3）；成员管理（按用户名添加、改角色、移除——至少保留一名项目管理员）；仓库管理（填 remote URL 或 `host/owner/repo`，自动归一化为小写）；**ACL 缺口**表（每个成员 × 每个仓库有没有可见权——没有的成员看不到关联会话的内容，到 `/admin` 授权）；归档（只读，不可逆）/删除（仅当没有任务） |

普通成员打开「配置」看到的是只读概览。

### 4.2 任务

任务字段与上限：

| 字段 | 说明 / 上限 |
|---|---|
| 标题 | 必填，≤ 200 字符 |
| 正文 / 验收标准 | Markdown，≤ 20000 字符 |
| 交付物 | 「路径 + 说明」列表，最多 50 条（告诉 agent 产物放哪，路径与命名写清楚） |
| 标签 | 最多 10 个，每个 ≤ 30 字符 |
| 处理人 | 必须是项目成员；网页与 agent 都可领 |
| 开始日期 / 截止日期 | 日期选择，双日期字段（表格与抽屉就地编辑） |
| 仓库 / 分支 | 必须是项目仓库列表里的 |
| 优先级 | 低 / 普通 / 高 / 紧急 |
| 截止日期 | — |

权限速记：**项目成员**都能建/改任务、评论、传附件；**删除/恢复**任务与**编辑/删除他人评论**只有任务创建者、项目管理员或站点 admin 可以；状态可任意流转，标「已完成」会记录完成时间。任务删除是软删除（回收站可见、可恢复），**任务号永不复用**。

任务详情页自上而下：标题与字段（状态流转按钮）、**简报**、正文与验收标准、附件、**关联会话**（展开内嵌会话原文、「另有 N 个」提示、手工关联/解除）、提交、评论、动态：

![任务详情页](docs/images/usage-task-detail.png)

### 4.3 会话怎么挂到任务上（任务标记）

任务详情页的**简报**区一键复制。简报第一行是任务标记，例如 `[lumen-task:T-5]`。把它连同背景一起贴进**任何** agent 的输入框，这条会话就会在服务端入库时**自动挂到 T-5**——不需要 lumen 启动过任何东西。

- agent 的回复里带着标记也算数（agent 从 MCP 领任务后复述标记，同样关联）。
- 检测扫全篇：先聊几句再贴简报一样能关联。
- 兜底：任务页「关联自己的会话」可以手工从**本人上传**的会话里挑选；看得到但没权限内容的会话只显示「另有 N 个会话你没有权限查看」（悬停解释）。
- 解除关联写墓碑：同一条会话不会被标记再次自动挂上；重新关联（手工）会清掉墓碑。
- 项目开了「关联即同意」后，关联会话对**全体项目成员**可见且是整个会话——界面上原样写明。关闭（默认）时，没有仓库 ACL 的成员只看到数量。
- 会话的可见性只由三条 SQL 谓词决定，关联不会让任何本来不可见的内容变可见（除显式开启的关联即同意）。

### 4.4 附件

任务详情页上传（也可由 agent 经 MCP 传，见 §8）。闸门两层：**敏感文件名**与**密钥内容**命中即拒（只报原因与行号，绝不回显内容）；单文件 ≤ 10 MiB、单任务合计 ≤ 50 MiB、最多 100 个。白名单内的图片在页面内直接预览，其余一律强制下载。

## 5. agent 参与任务的三条路

| 路 | 适合谁 | 怎么做 |
|---|---|---|
| **简报粘贴**（零适配） | 任何能聊天的 agent | 复制简报 → 贴进 agent → 干活 → 产物按交付物路径放 → 在网页上传或让 agent 走 MCP |
| **lumen mcp**（横切，推荐） | 支持 MCP 协议的 agent | 领任务、改状态、发评论、传交付物全部在对话里完成，见 §8 |
| **仓库约定文件** | 所有 coding agent | 项目仓库里的 `AGENTS.md`、`.claude/`、`.codex/` 等约定文件 agent 原生读取，不需要 lumen 安装 |

## 6. 团队仓库对账（lumen sync）

**团队仓库是团队级资源的真相**：skill、MCP 定义放仓库，评审/历史/回滚全部由 git 托管平台白送。守护进程每 60 秒拉一次仓库，把期望状态落到本机：

```bash
lumen sync https://github.com/<团队>/<仓库>.git          # 配置并立即对账一轮
lumen sync https://github.com/<团队>/<仓库>.git --ref dev  # 钉住分支
lumen sync status    # 仓库、最近一轮逐条目结果（新增/更新/移除/失败）
lumen sync off       # 卸载全部对账来源的条目并清除配置
```

### 6.1 仓库布局

```
skills/<名称>/SKILL.md   # 每个 skill 一个目录；SKILL.md 带 frontmatter（name/description）
mcp/<名称>.yaml          # MCP 定义；密钥用 {{lumen-secret:槽名}} 声明，明文密钥会被拒装
docs/                    # 团队资料（阶段二后续做资产库视图，对账暂不消费）
lumen.yaml、rules/       # 预留，v1 对账忽略
```

约束：条目名 `[a-z0-9][a-z0-9-]{0,63}`；`mcp/*.yaml` 手写子集解析——`args`/`env` 用块写法（下一行缩进），流式写法（`args: [a, b]`）会明确报错；**整行注释安全**（注释里的语法示例不会误伤）。

对账语义（可依赖）：

| 仓库变化 | 本机行为 |
|---|---|
| 新增条目 | 安装（skill 版本目录 + junction 进各 agent；MCP 写进各 agent 配置） |
| 内容变化 | 更新（版本号 +1，旧版本目录清理；成员手改过的实体自动进 backup，不覆盖） |
| 条目删除 | 本机卸载（链接摘除、配置条目移除） |
| `git pull` 失败 / 明文密钥 / 名字不合法 | **冲突即停**：该条目保持旧版本可用，其余条目继续；下轮重试 |
| 换仓库地址 | 旧仓库的条目全部卸载，装新仓库的 |

### 6.2 密钥槽

`mcp/*.yaml` 里写 `{{lumen-secret:槽名}}`，**值永不进仓库**。槽值的来源按顺序：OS keyring（`lumen secret set` 录入，见 §9）→ 环境变量 `LUMEN_SECRET_<槽名>`。槽名用**大写字母/数字/下划线**（与环境变量约定一致；小写会被拒装）。缺值的条目停在 `needs_secret`，补上后下一轮自动装上。

示例（[lumen-test](https://github.com/JJFighting/lumen-test) 是一个可参照的测试仓库）：

```yaml
# mcp/demo-echo.yaml
transport: stdio
command: git
args:
  - "--version"
env:
  DEMO_TOKEN: "{{lumen-secret:DEMO_TOKEN}}"
```

## 7. hook 会话采集（lumen hooks）

> 这是对「只用 watcher 采集」的一次显式扩展（2026-12-04）：hook 是**加法**来源，安装与否由成员亲手决定；接收器永远 exit 0、不联网、绝不打断 agent。

```bash
lumen hooks status                  # 25 家工具逐行：已装 / 未安装 / 未装（工具不存在）/ 无 hook 面
lumen hooks install --tool claude   # 把 lumen 的采集条目写进该工具的配置
lumen hooks install                 # 给所有已检测到的工具装
lumen hooks remove  --tool claude   # 卸载（只删 lumen 的条目，他人条目原样；可完整回滚）
```

- 支持 23 家有 hook 面的工具（trae/trae-cn 无 hook 机制，同样不在 teamai-cli 的支持范围）。
- 安装只写 lumen 自己的条目（manifest 记账）；重复安装是空操作。
- Codex 家族安装后工具侧可能有信任提示，按工具指引重新信任即可；沙盒模式下 hook 事件可能写不出（**设计上接受为丢失，不影响 agent**）。
- 对 Claude Code / Codex / ZCode 三家，hook 事件只作**实时信号**（会话内容仍由 watcher 从会话文件采集，避免一稿两传）；对其余工具（Cursor / Copilot / Qoder /……），hook 事件合成的会话是它们唯一的采集通道，来源标记为 `hook-<工具名>`。

## 8. lumen mcp（agent 的看板工具）

`lumen mcp` 是一个 stdio MCP server：**agent 作为子进程启动它**，就能直接操作看板。这是 MCP 协议，是各家 agent 的正式扩展机制，不是 hook。

```bash
lumen mcp install            # 写进 Claude Code 与 Codex 的用户级 MCP 配置
lumen mcp install --print    # 只打印条目，供其他支持 MCP 的 agent 手工粘贴
lumen mcp status             # 两家各自的安装状态
lumen mcp uninstall
```

条目形状（其他 agent 照此粘贴）：

```json
{ "mcpServers": { "lumen": { "command": "<lumen 的绝对路径>", "args": ["mcp"] } } }
```

工具面（agent 对话里直接说，模型自己调）：

| 工具 | 干什么 | 例 |
|---|---|---|
| `task_list` | 我可见的任务列表（可按项目/状态/处理人过滤） | 「看看我有哪些任务」 |
| `task_get` | 任务全文 + 简报 + 最近评论 + 关联会话摘要 | 「把 T-5 的验收标准给我」 |
| `task_update` | 改状态 / 领任务（`assignee: "me"`）/ 改优先级 / 分支 / 截止 | 「我来做 T-5」 |
| `task_comment` | 发评论 | 「T-5 有个坑，留个评论」 |
| `task_attach` | 上传交付物（工作目录内的文件；闸门与网页同一套） | 「把 report.md 交给 T-5」 |

- 写操作的返回文本带任务标记（如「已更新 [lumen-task:T-5]：状态 待开始 → 进行中」），agent 复述它，会话就自动关联上了。
- 经 MCP **不能**改标题/正文/验收标准/交付物声明——任务规格的修改走网页，agent 有建议就发评论。
- 未登录时工具返回登录指引，进程不退出；登录后不用重启 agent。
- Codex 沙盒/审批下的表现是已知验收项：不能用就退回简报粘贴 + 网页操作（任务闭环不依赖 MCP）。

## 9. skill / MCP 分享与密钥

除对账外，lumen 还有既有的**网页分享流**（S1–S3）：成员本机检测到的 skill 与 MCP 清单自动上报（`lumen share on|off`，默认开、只含元数据不含密钥值）→ 网页「共享」tab 里把某个 skill/MCP 发布给团队 → 其他成员在「共享」页一键导入（装进自己的 agent，密钥槽缺值会提示）。

```bash
lumen secret set <MCP名> <槽名>   # 隐藏输入，存 OS keyring
lumen secret rm  <MCP名> <槽名>
lumen library list                # 本机装了哪些分享
lumen library uninstall <name>    # 本地卸载（服务端状态由守护进程下轮上报收敛）
```

密钥槽的取值顺序（分享与对账共用）：keyring → 环境变量 `LUMEN_SECRET_<槽名>`。

## 10. 本机控制台（lumen ui）

`lumen ui` 打开设备侧常用功能的图形入口，有两种形态，由构建时的标签决定：

- **默认构建：浏览器模式**——起一个**只监听 127.0.0.1** 的本机控制台并自动打开浏览器（本机装了 Edge/Chrome 时以 `--app` 独立窗口打开，无地址栏，否则用系统默认浏览器）。
- **`-tags wails` 构建的客户端：桌面窗口 + 系统托盘**——`lumen ui` 直接开一个真正的桌面窗口（控制台页面经 Wails 内部管线送达，不经 TCP、无令牌），托盘图标常驻：左键点击显示主窗口，右键菜单可「打开主窗口 / 退出」；**关闭窗口即退出 ui 进程**（watcher 是另一个进程，不受影响）。加 `--browser` 回到浏览器模式（调试与降级口）。

控制台页面两种形态完全相同：

- **状态总览**：登录（用户名 + 服务器）、会话采集（watcher 运行中/未运行）、团队仓库对账配置、hook 安装概况；一键打开团队网页。
- **团队仓库对账**：填仓库地址与分支 → 保存配置（watcher 每 60 秒自动对账）→ **立即对账**看逐条目结果（新增/更新/移除/失败/阻止）；「关闭并卸载」卸掉全部对账条目。
- **hook 采集**：25 家工具逐行检测/安装/卸载，可批量「安装全部已检测」。

```bash
lumen ui                     # 起控制台并打开浏览器（默认构建）或桌面窗口（wails 构建）
lumen ui --addr 127.0.0.1:49800 --no-open   # 浏览器模式：指定端口 / 只打印 URL
lumen ui --browser           # wails 构建里强制浏览器模式
```

安全：浏览器模式只绑回环；每次启动生成随机令牌，打开的 URL 自带令牌，没有令牌的请求一律 404（本机其它进程与跨源页面都摸不到）。桌面窗口模式不经任何 TCP 监听（页面由 webview 内部管线送达，进程外没有通道），所以不再需要令牌。控制台与 CLI 是同一条实现链，不新增任何写入口。

## 11. CLI 参考

| 命令 | 说明 |
|---|---|
| `lumen login <host>` | 设备码登录（浏览器授权），token 存 OS keyring |
| `lumen status` | 登录态 + watcher 运行状态 |
| `lumen watch` | 前台启动采集循环 `[--once] [--backfill] [--interval 10s] [--quiet] [--detach]`（`install` 之后通常不用手敲；`--detach` 后台分离，登录自启不弹终端） |
| `lumen install` | 复制到稳定路径 + 注册开机自启 + 立即拉起 |
| `lumen upload <file>` | 手动上传单个会话文件（按路径识别来源：`.claude/projects/` 或 `.codex/sessions/` 之下） |
| `lumen allow` / `deny` | 允许/禁止当前目录对应仓库的上传 |
| `lumen share on\|off` | 打开/关闭 skill 与 MCP **清单**的上报 |
| `lumen hooks install\|remove\|status [--tool <id>]` | hook 采集条目的安装/卸载/查看（§7） |
| `lumen hook <event> --tool <id>` | hook 接收器（由 agent 工具调用，一般不用手敲；stdin JSON → 本机 spool，永远 exit 0） |
| `lumen sync <仓库地址> [--ref main]` \| `off` \| `status` | 团队仓库对账（§6） |
| `lumen mcp` | 运行 MCP server（由 agent 启动） |
| `lumen mcp install [--print]` \| `uninstall` \| `status` | 两家的 lumen MCP 条目（§8） |
| `lumen secret set\|rm <MCP名> <槽名>` | 共享 MCP 密钥的录入/删除（OS keyring） |
| `lumen library list` \| `uninstall <name>` | 本机已装分享 / 本地卸载 |
| `lumen ui` | 本机图形控制台（§10）：默认构建=浏览器；`-tags wails` 构建=桌面窗口+托盘，`--browser` 强制浏览器模式 |
| `lumen logout` | 退出登录（吊销服务端会话 + 清本机凭据与采集指纹；watcher 运行中会拒绝） |

## 12. 配置与环境变量

**`settings.json`**（`LUMEN_CONFIG_DIR` 目录下，人类可编辑）：

```jsonc
{
  "mode": "denylist",          // 上传过滤：denylist（默认，deny 才屏蔽）| allowlist（allow 才上传）
  "repos": { "github.com/o/r": { "allowed": false } },
  "share":  { "catalog": true },   // skill/MCP 清单上报开关（null 视为开）
  "sync":   { "repo": "https://github.com/<团队>/<仓库>.git", "ref": "main" }  // lumen sync 写入
}
```

| 环境变量 | 含义 |
|---|---|
| `LUMEN_CONFIG_DIR` | 客户端配置/状态目录的覆盖（多实例、测试用） |
| `LUMEN_TOKEN` | 无 keyring 环境的登录兜底（64 位十六进制；与 server.json 的 host 搭配） |
| `LUMEN_SECRET_<槽名>` | MCP 密钥槽的兜底值（keyring 之后的第二来源；槽名原样拼接） |
| `LUMEN_SINGLETON_PORT` | watcher 单例锁端口覆盖（默认 49731；冒烟/多实例隔离用，生产不设） |
| `LUMEN_DATA`、`LUMEN_ADDR`、`LUMEN_SECRET` | 服务端：数据目录、监听地址、会话签名密钥（见 DEPLOY.md） |

## 13. 常见问题

**Q：watcher 起不来，提示端口 49731 被占？**
已有一个 lumen watcher 在跑（单例锁）。`lumen status` 能看到它；测试或多实例场景用 `LUMEN_SINGLETON_PORT` 换端口。

**Q：`lumen watch --once` 之后网页上没有会话？**
`--once` 内部要走 3 轮才达到稳定（去抖），单轮/两轮不上传是正常的。另外确认该仓库没被 `lumen deny`。

**Q：会话上传了，但任务页里看不到内容？**
看「关联会话」区的「另有 N 个」提示：那是 D12 默认——你的成员身份没有该仓库的 ACL。请管理员在 `/admin` 授权，或让项目管理员开启「关联即同意」。

**Q：agent 没在列表里 / 它的会话不上平台？**
能力分级：没有解析器的 agent 走 **hook 合成**（§7 装 hook 即可，来源 `hook-<工具名>`）；hook 面也没有的（如 Trae），任务功能照常，交付物手工上传。

**Q：`lumen sync` 报「args 只支持块写法」？**
团队仓库的 `mcp/*.yaml` 用手写子集解析：`args`/`env` 写成下一行缩进的块列表/块映射，不支持流式 `args: [a, b]` 与行内注释；整行注释安全。

**Q：对账装 MCP 时提示密钥缺失？**
`lumen secret set` 目前只覆盖分享来源；对账条目用环境变量 `LUMEN_SECRET_<槽名>`（槽名原样拼接，推荐全大写）提供值，下一轮自动装上。

**Q：卸载 hook / sync 会不会动我自己的配置？**
不会。hook 安装只写带 lumen 标记的条目（manifest 记账），卸载逐条摘除、他人条目原样；对账卸载遇到成员手改过的内容会自动进备份目录而不是覆盖。

**Q：Codex 沙盒下 hook / MCP 能用吗？**
hook 设计为 fail-open（写不出就丢事件，不影响 agent）；MCP 在 Codex 下的实测是进行中的验收项。两者都不能用时：会话走 watcher 文件采集、任务操作走网页——任务闭环不依赖任何适配。

**Q：特长的会话，详情页 Ctrl+F 搜不到后面的内容？**
超过约 400 段（一千多条消息）的会话是**渐进渲染**的：先出开头，往下滚到附近再渲染后面的，这样打开时不会卡住一两秒。还没渲染到的部分浏览器搜索不到、也不会被打印——往下滚一遍（或把滚动条拖到底）就全有了。常规长度的会话不受影响，照旧一次渲染完。

---

*本文对应 lumen `collab-stage2` 分支（含协作 C1、hook 会话采集、阶段二对账、lumen mcp 与协作网页）。部署细节见 [DEPLOY.md](DEPLOY.md)；设计文档见 `docs/superpowers/specs/`。*
