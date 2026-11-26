# Lumen ZCode 会话采集：实机验收清单

**状态**：待用户在真机上执行。自动化测试已全绿（`go test ./...`），下面是自动化覆盖不到、需要在真实 ZCode 环境确认的项。

**设计文档**：`docs/superpowers/specs/2026-11-26-lumen-zcode-source-design.md` §11

## 0. 隔离环境（必须）

验收会把本机全部 ZCode 会话（约 349 个，含隐私内容）上传到一个临时服务端。**不要指向团队正式服务端。**

- `LUMEN_CONFIG_DIR` 指向临时目录：watcher 的指纹库与 `server.json` 都写在这里，不影响正式配置。
- `LUMEN_DATA` 指向临时目录：服务端的 SQLite 与图片 blob 都落在这里，验收完整个删除。
- 登录临时服务器会在系统凭据管理器里多一条 host 为临时地址的记录。凭据按 host 区分，不影响正式服务器的那条。
- 本机 3000 端口被占用时，服务端加 `-addr 127.0.0.1:3999`，下文地址同步替换。

```bash
# 两个终端都要执行
export LUMEN_CONFIG_DIR="$(mktemp -d)"
export LUMEN_DATA="$(mktemp -d)"
export LUMEN_SECRET=acceptance-only-secret

# 终端 1：临时服务端（先预置测试账号，再常驻）
./lumen-server.exe -seed-admin tester:tester12345
./lumen-server.exe

# 终端 2：登录后回填历史
./lumen.exe login http://127.0.0.1:3000     # 浏览器里用 tester / tester12345 授权
./lumen.exe watch --once --backfill         # 验收项 A1
```

## 1. 验收项

| # | 场景 | 预期 | 结果 |
|---|---|---|---|
| A1 | ZCode 运行中，`lumen watch --once --backfill` | 本机 349 个会话全部入库（327 interactive + 22 fork），subagent 为 0 | 待填 |
| A2 | 新建 ZCode 会话发一条消息 | 3 轮（约 30 秒）内出现在服务端列表 | 待填 |
| A3 | 打开一个 ZCode 会话详情 | 用户 / 助手 / 思考 / 工具调用渲染正常；来源标签为 ZCode；图片可见；Edit 有 diff；Read 行号不重复 | 待填 |
| A4 | 用量 | token 与 ZCode 显示同量级且非 0；费用为 0 | 待填 |
| A5 | 最大会话（约 23.5MB） | 上传成功，记录耗时 | 待填 |
| A6 | 关闭 ZCode，跑一轮 watcher，再启动 ZCode | ZCode 正常打开、正常对话（验证只读旁路文件无害） | 待填 |
| A7 | watcher 运行期间正常使用 ZCode | 无卡顿、无报错 | 待填 |
| A8 | 回填一个 2026-08 的旧会话 | 用户提问齐全，token 非 0 | 待填 |
| A9 | `lumen watch` 持续运行 10 分钟 | codex / claude 的会话照常上传，未因 zcode 变慢 | 待填 |

A5 的耗时看 watcher 日志里该会话 `uploaded zcode:<id> …` 前后的时间；A8 可在列表里按时间翻到 8 月的会话，对照 ZCode 里同一个会话。

## 2. 验收后清理

```bash
# 停掉终端 1 的服务端与 watcher 后
rm -rf "$LUMEN_CONFIG_DIR" "$LUMEN_DATA"
unset LUMEN_CONFIG_DIR LUMEN_DATA LUMEN_SECRET
```

真实会话数据只存在于上面两个临时目录里，删除即清理完毕。

---

## 3. 本地全链路预验（2026-11-27，已由 agent 执行）

按用户指定的 8 步在隔离环境（临时 LUMEN_CONFIG_DIR / LUMEN_DATA，127.0.0.1:3990）走通全链路：
构建 → 起服务端 → `-seed-admin` tester → admin UI 建 client1 → device flow 客户端登录（browser 批准）
→ `claude -p` 生成新会话（标记 LUMEN-E2E-MARKER-1126）→ `watch --once` 采集 → admin 浏览器验证
→ ACL 矩阵授权 → client1 浏览器验证 → client2 零授权负向验证。

结果：213 会话入库（zcode 193+ / claude-code 9 / codex 3），42.4 亿 tokens、费用 $0（按设计），
5 仓库归属正确，详情页/徽标/统计/ACL 全部正常；client2 零授权可见 0 条。

**抓到并修复一个真 bug**（commit 9b3e5cc）：`Redact` 曾对原始 JSON 文本直接应用 1647 条密钥正则，
宽跨度长尾模式（`(webhook).+(secret|token|key).+`，巨匹配 1873 字节）把 `"numLines":170` 等数字值
一并掩码成非法 JSON，首轮 9 个会话上传失败。改为值级脱敏（解码 → 只对字符串值脱敏 → 重编码），
失败会话凭"失败不记指纹"语义自动重试成功（第二轮 12 上传 0 失败）。

**流程备注**：device flow 的归属取决于谁在浏览器批准——客户端要以 client1 身份登录，批准时浏览器
必须处于 client1 会话。前端无登出按钮（预验中用 API /api/auth/logout 代替，记为待办）。
