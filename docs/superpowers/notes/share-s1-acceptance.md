# Lumen 分享 S1「设备与清单」验收记录

**日期**：2026-11-27（干跑时预填；实施后重跑 §2，并补 §3）
**Spec**：`docs/superpowers/specs/2026-11-27-lumen-share-design.md`（§13 的 S1、§15）
**Plan**：`docs/superpowers/plans/2026-11-27-lumen-share-s1-devices-catalog.md`

## 1. 自动化测试覆盖的行为

| 行为 | 测试 |
|---|---|
| 名字命中敏感词（按词，不按子串）；槽名的生成 | `internal/share` `TestSensitiveName` `TestSlotName` |
| 四类位置的值换成密钥槽；提取后的定义里没有原始值 | `TestExtractSecrets`（带 `leak` 的用例）、`TestExtractSecretsDeterministic` |
| 已有的槽保留原槽名；占位符不算残留的密钥 | `TestExtractSecrets`（「已经是一个槽」的几个用例）、`TestExtractSecretsSlotIsNotLeftover` |
| skill 清单的指纹与文件顺序、描述无关，任一字段变化都改变它 | `TestManifestContentSHA` |
| `..` 与点开头的名字不合法 | `TestValidName` |
| 七张表建成，schema 版本是 2 | `internal/db` `TestShareMigrationCreatesTables` |
| 一个 token 一台设备；session 删了，设备也没了 | `TestUpsertDeviceIsIdempotentPerToken` |
| 只列出自己的设备 | `TestListDevicesOnlyMine` |
| 清单整体替换；删设备时清单随之消失 | `TestReplaceCatalog` |
| junction 被识别成 skill 并解析出真实目录；悬空的链接、点开头的名字跳过 | `internal/agentcfg` `TestListSkillDirs`、`TestResolve` |
| 删链接只删链接本身（S3 卸载的前提） | `TestRemoveLinkKeepsTarget` |
| `~/.claude.json` 里的登录账号与项目历史不进定义 | `TestReadClaudeMCP` |
| Codex 的引用式密钥变成槽 | `TestReadCodexMCP` |
| 清单开关默认开、落盘、老的配置文件按开处理 | `internal/client` `TestSettingsCatalogSwitch`、`TestSettingsCatalogLegacyFile` |
| 三个设备侧调用的方法与路径正确 | `TestShareAPICalls` |
| 同一份内容经链接与共享目录出现时归并成一个条目 | `internal/library` `TestScanSkillsMergeByRealDir` |
| 清单里没有密钥值、args、url | `TestScanMCPMergesAndMasks` |
| 没变化不重复上报；服务端出错，下一轮重试 | `TestTickRegistersAndReportsOnce`、`TestTickStopsAtFirstFailure` |
| 设备端点只认 Bearer，持 cookie 得到 401 | `internal/api` `TestDeviceEndpointsRejectCookie` |
| 别人动不了我的设备，也看不出它在不在 | `TestDeviceSettingsAndOwnership` |
| 真实的客户端循环对着真实的 handler 跑通 | `TestShareLoopAgainstServer` |
| `--once` 不启动分享循环；分享循环不影响采集这一轮 | `internal/watcher` `TestStartShareLoop`、`TestShareLoopCoexistsWithCapture` |

## 2. 进程级冒烟

脚本是 `scripts/share-s1-smoke.sh`，前提是没有别的 lumen watcher 在跑（它占着单例锁端口 49731）：

```bash
bash scripts/share-s1-smoke.sh . "$TEMP/lumen-s1-smoke"
```

| 日期 | 跑的是哪个 | 结果 |
|---|---|---|
| 2026-11-27 | 干跑副本的 `share` 分支（Task 1–8 的八个提交） | 通过：`ok   设备已登记，两个 skill 与一个 MCP 在清单里，junction 归并了，密钥值没有上传` |
| 2026-11-27 | 实施后的 `share` 分支（Task 1–8 已提交；本任务的脚本与记录当时在工作树里未提交，随提交 `41f779d` 入库） | 通过：`ok   设备已登记，两个 skill 与一个 MCP 在清单里，junction 归并了，密钥值没有上传` |
| 2026-11-27 | 复审修复后的 `share` 分支（假家目录加第二个 http 类型的 MCP；断言补 skill 数量闸、url 不上传、hasLeftover、validName） | 通过：`ok   设备已登记，两个 skill 与两个 MCP 在清单里，junction 归并了，密钥值没有上传` |

## 3. 真机验收（DEFERRED-USER）

这些要在真实环境里由人来做，自动化替代不了。

**做之前先知道一件事。** 升级后的 lumen 客户端默认会上报 skill 与 MCP 的清单元数据：名字、描述、指纹、来源设备。要连真实的服务器之前，先确认这是你想要的。想先关掉，在设备上运行 `lumen share off`。

| # | 步骤 | 通过标准 | 结果 |
|---|---|---|---|
| A1 | 在装了 Claude Code 与 Codex 的机器上登录并运行 `lumen watch`，打开网页的「分享 → 我的清单」 | 一分钟内出现本机的 skill 与 MCP；junction 形式的 skill 也在，而且只出现一次 | 待填 |
| A2 | 在同一台机器上再放一份内容不同、名字相同的 skill | 两条都标出「本机另有同名而内容不同的条目」 | 待填 |
| A3 | 运行 `lumen share off`，等一分钟，刷新网页 | 「我的设备」里这台设备显示「已关闭」；清单保留 | 待填 |
| A4 | 在「我的设备」里给一台设备改名，再移除它 | 名字立即更新；移除之后，watcher 的下一轮重新登记 | 待填 |
| A5 | 两台设备登录同一个账号 | 同一份内容归并成一个条目，「来源设备」列出两台，最近在线的在前 | 待填 |
| A6 | 在浏览器里直接看 `/shares` | 布局与「管理后台」一致，窄窗口下没有横向溢出 | 待填 |

做 A1–A6 需要真实 `lumen login`：会在 OS 凭据管理器按 host 留下记录、在真实服务器登记这台设备。跑完可以从网页的「我的设备」里移除设备；keyring 条目按 host 存放，互不冲突，不影响以后连别的服务器。

## 4. 已知限制与教训

- 清单上报的指纹只存在进程内，重启后第一轮会重新上报一次。
- 网页没有前端测试，页面只靠 `tsc --noEmit` 与构建把关。
- **冒烟脚本的第一版漏了导出隔离变量。** watcher 读的是真实的家目录与真实的登录态。那次没出事，只因为这台机器上没有装过 lumen 客户端。任何启动 lumen 客户端的脚本都必须显式导出 `USERPROFILE`、`HOME`、`LUMEN_CONFIG_DIR`，并在启动之前断言它们生效。脚本里现在有这两道闸。
