# 会话页按工作目录归类（项目文件夹栏）

**日期**：2026-12-08　　**状态**：设计已确认（用户选择：左侧项目栏；统计跟随项目；仓库下拉保留为次级筛选）
**前置**：lumen v0.2.0 会话页（`web/src/pages/List.tsx`、`internal/api/read_handlers.go`、`internal/db/queries.go`、`internal/api/stats_handlers.go`）
**一句话**：会话页左侧按工作目录（`cwd`）列出项目文件夹，点选后列表与统计跟随；「全部会话」保留全局时间线；仓库下拉作为次级筛选保留。

## 0. 一页结论

- **分组键 = `transcripts.cwd` 原值**；空/NULL 归「未归类」。转换器已经把 cwd 归一成 `~\...`，同一目录跨 agent 能合并；Windows 大小写变体不合并（先接受，后续需要再加规范化）。
- **新接口** `GET /api/transcripts/folders`；列表 `GET /api/transcripts?folder=<cwd>`；统计 `GET /api/stats/overview?folder=<cwd>`。
- **布局**：左侧 240px 项目文件夹栏 + 右侧主列；`lg` 以下左栏隐藏，在 TopNav 出现项目下拉。
- **状态**：`?folder=<cwd>` 存进 URL；「全部会话」清掉参数；刷新/分享/前进后退保持。
- **统计**：选中文件夹时 mine / team 都按该文件夹过滤；左栏计数是全时间，和统计卡片的 7/30 天窗口分开标注。
- **不加表字段**：key 就是 cwd 字符串；新增索引 `idx_transcripts_cwd(cwd, updated_at DESC)`（migration 0008）。
- **不做**：拖拽归类、手动改名、跨设备合并、目录树形展示、统计窗口语义变更、搜索服务端化、移除仓库下拉。

## 1. 背景

当前会话页是单列扁平列表，只有「全部仓库」下拉。实测本机 310 条会话：

- 261 条 `repo_id` 为空，仓库筛选只能覆盖 49 条；
- `cwd` 覆盖全部 310 条，可归出 31 个项目文件夹（learnRemote 103、AI-Chat 78、linear 24、Atlas 15…）。

agent 客户端都按项目（文件夹）组织会话，lumen 缺这一层，所以「仓库筛选」看起来怎么选都乱。

## 2. 目标与非目标

| # | 目标 | 怎么算达成 |
|---|---|---|
| G1 | 全部会话都能按工作目录归类 | 310 条会话归入 31 个文件夹；空 cwd 也有「未归类」 |
| G2 | 列表与统计跟随选中的文件夹 | 点选后列表只显示该目录会话，统计卡片数字同步变化 |
| G3 | 全局时间线保留 | 「全部会话」仍是现在的扁平列表 |
| G4 | 权限不扩大 | 文件夹列表/过滤沿用 `TranscriptCanSeeSQL`，与列表/详情同一谓词 |
| G5 | 状态可刷新/分享 | `?folder=` 在刷新、复制 URL、前进后退后保持 |

**非目标**：拖拽归类、手动改名、跨设备/跨路径合并、目录树形展示、统计窗口语义变更、搜索改服务端、移除仓库下拉、按文件夹分页。

## 3. 决策

| # | 决策 | 状态 | 理由 |
|---|---|---|---|
| D1 | 分组键用 `cwd` 原值 | 已定 | 转换器已统一 `~` 折叠；不引入规范化复杂度，避免 Linux 大小写敏感路径被错误合并 |
| D2 | 显示名 = 目录 basename；`~` → 「主目录」；空 → 「未归类」；ZCode workspace UUID → 「工作区 + 短 id」 | 已定 | 和 agent 客户端的项目命名习惯一致；ZCode workspace 的 UUID 不适合直接当名字 |
| D3 | 左侧项目栏 + 右侧主列 | 已定 | 用户选择；最接近 ZCode / Claude Code 的项目归类体验 |
| D4 | 统计跟随选中的文件夹 | 已定 | 用户选择；卡片数字和列表对得上 |
| D5 | 仓库下拉保留为次级筛选 | 已定 | 用户选择；跨文件夹看某个 git 仓库仍有用，可与文件夹叠加 |
| D6 | `?folder=` 存 URL 状态 | 建议 | 刷新/分享/前进后退天然可用；比本地 state 多一层但收益明确 |
| D7 | 左栏计数全时间，统计卡片 7/30 天窗口 | 建议 | 两个口径都有用；UI 标注清楚即可，不强行统一 |
| D8 | 不加表字段，新增索引 0008 | 建议 | `cwd` 已存在；索引主要服务 `folder` 精确过滤，分组聚合走一次扫描 |
| D9 | 文件夹列表失败不阻塞主列表 | 建议 | 侧栏是导航增强，不能让会话页整体不可用 |
| D10 | 名称/父目录在前端由纯函数从 `path` 派生 | 建议 | 服务端只返回 key/path/计数，前端一处实现、可用 bun 单测 |

## 4. 归类规则

### 4.1 分组键

- 取 `transcripts.cwd` 原值；`NULL` 与 `''` 合并为「未归类」（key = `''`）。
- 不做大小写/分隔符规范化：Windows 路径大小写不敏感，但 Linux 服务端无法判断客户端路径语义；错误合并比保留两个分组更糟。当前数据没有变体。

### 4.2 显示名与父目录（前端纯函数）

- 名称：把 `\` 统一成 `/` 后取最后一段；`~` → 「主目录」；空 → 「未归类」；`C:\` → `C:`；POSIX 根 `/` → `/`。
- ZCode workspace：路径含 `/.zcode/workspace/` 且 basename 是 UUID 时，名称为「工作区 <UUID 前 8 位>」。
- 父目录：最后一段之前的路径；保留原始分隔符风格（原路径含 `\` 则输出 `\`）；`~`、盘符根、空 → 空串。
- 完整路径放在 `title` 里；侧栏一行名称 + 一行父目录（都截断）。
- 实现放 `web/src/lib/folder.ts`：`folderName(path)`、`folderParent(path)`，供侧栏、移动端下拉、列表行与搜索共用。

### 4.3 排序与计数

- 文件夹按最后活动（`MAX(updated_at)`）倒序，同刻按 path 升序稳定排序。
- 「全部会话」置顶，计数 = 各文件夹会话数之和。
- 每项显示全时间会话数；`title` 附最后活动与 tokens。
- 权限：`TranscriptCanSeeSQL`，与列表/详情完全同构。

## 5. 后端接口

### 5.1 `GET /api/transcripts/folders`

返回当前用户可见的文件夹分组：

```json
{
  "folders": [
    {
      "key": "~\\IdeaProjects\\AI-Chat",
      "path": "~\\IdeaProjects\\AI-Chat",
      "sessions": 78,
      "tokens": 1234567,
      "lastActivity": 1796725815249
    }
  ]
}
```

- `key` 与 `path` 在 v1 相同；保留两个字段是为了将来做规范化时不破坏契约。
- 未归类：`key` / `path` 均为 `""`。
- SQL 形态：

```sql
SELECT COALESCE(t.cwd,'') AS folder, COUNT(*),
       COALESCE(SUM(t.total_tokens),0), COALESCE(MAX(t.updated_at),0)
FROM transcripts t
WHERE <TranscriptCanSeeSQL>
GROUP BY COALESCE(t.cwd,'')
ORDER BY MAX(t.updated_at) DESC, folder ASC
```

- `GROUP BY COALESCE(t.cwd,'')` 把 NULL 与 `''` 合并成「未归类」；按 `t.cwd` 分组会把两者拆成两组。
- 路由注册在 `/transcripts/{id}` 之前，避免被参数段吞掉。

### 5.2 `GET /api/transcripts?folder=<cwd>`

- 参数**不存在** = 不过滤；参数存在但为空 = 只看未归类（`cwd IS NULL OR cwd=''`）；非空 = `t.cwd = ?` 精确匹配。
- 与现有 `repo`、`mine`、`cursor`、`limit` 叠加；keyset 分页不变。
- `ListVisibleTranscripts` 增加 `folder *string` 参数（nil = 不过滤，`&""` = 未归类）。

### 5.3 `GET /api/stats/overview?days=7&folder=<cwd>`

- 参数语义同 5.2；`cond` 追加同样的 cwd 条件，mine 与 team 两条聚合都生效。
- 未传 `folder` 时行为与现在完全一致。

### 5.4 数据库

- 新增 migration `0008_folder_index.sql`：

```sql
CREATE INDEX IF NOT EXISTS idx_transcripts_cwd
  ON transcripts(cwd, updated_at DESC);
```

- 不改 `transcripts` 表结构，不需要回填。

## 6. 前端设计

### 6.1 布局

```text
┌ lumen  会话 项目 共享 设备 本机 管理 ─ [项目▾(窄屏)] [搜索] [仓库▾] [退出] ┐
├──────────────────┬──────────────────────────────────────────────┤
│ 项目文件夹  31    │ 统计卡片（跟随选中文件夹）                     │
│ ○ 全部会话   310  │ ┌────┐┌────┐┌────┐┌────┐                     │
│ ● learnRemote 103│ └────┘└────┘└────┘└────┘                     │
│ ● AI-Chat    78  │ AI-Chat  ~\IdeaProjects\AI-Chat   78 会话 [全部]│
│ ● linear     24  │ ┌ zcode … 12-08 18:14 ─────────────────────┐ │
│ ● Atlas      15  │ └───────────────────────────────────────────┘ │
│ …                │ …                                            │
└──────────────────┴──────────────────────────────────────────────┘
```

- 页面容器从 `max-w-4xl` 放宽到 `max-w-7xl`；TopNav 仍全宽。
- `lg` 及以上：`grid-cols-[240px_minmax(0,1fr)]`，左栏 sticky、`max-h-[calc(100vh-2rem)]`、可滚动。
- `lg` 以下：左栏 `hidden`；TopNav 里出现项目下拉（`lg:hidden`），选项与左栏一致。
- 主列顺序保持：统计卡片 → 选中文件夹标题（全部视图不显示）→ 会话列表。

### 6.2 左侧文件夹栏

- 标题「项目文件夹」+ 文件夹数量。
- 「全部会话」置顶，显示总计数；选中态与 TopNav 一致（`bg-zinc-100 text-zinc-900`，主题变量自动翻转）。
- 每个文件夹两行：第一行名称（截断）+ 会话数徽章；第二行父目录（截断、弱化）。
- `title`：完整路径、会话数、最后活动、tokens。
- 加载中显示 3 个骨架项；失败显示「项目加载失败」+ 重试按钮；空显示「还没有会话」。
- 不做侧栏搜索、不做虚拟列表；31 项直接滚动。

### 6.3 主列

- 统计卡片接收 `folder: string | null`；query key 与请求参数都带上 folder。
- 选中文件夹时显示紧凑标题：名称、完整路径（mono、截断）、会话数、「全部会话」返回链接。
- 会话行第二行加目录名（仅全部视图显示；文件夹视图里目录是隐含的，避免重复）；仓库/分支继续显示。
- 搜索在模型/用户之外增加目录名与完整 cwd 匹配。
- 仓库下拉保留为次级筛选；与 folder 叠加后为空时，空状态提示「清除仓库筛选」。
- 空状态：
  - 文件夹 + 仓库筛选都生效且无结果 → 「当前筛选下没有会话」+ 清除仓库筛选；
  - 只选文件夹且无会话 → 「这个文件夹还没有会话」；
  - 全部视图 → 沿用现有文案。

### 6.4 URL 状态

- 用 `useSearchParams`：`folder` 不存在 = 全部；`folder=`（空值）= 未归类；其余 = 该 cwd。
- 点文件夹写入 `folder`；点「全部会话」删除 `folder`；仓库筛选仍是本地 state（不进 URL）。
- 使用默认 push，前进/后退可回到上一个文件夹。

### 6.5 主题与响应式

- 只用现有 zinc/sky 变量，不写死颜色；亮色主题靠 `html.light` 的变量翻转。
- 窄屏不出现双栏；项目下拉与仓库下拉并存，TopNav 已是 `flex-wrap`。
- 列表与统计保持现有最大宽度行为，主列 `min-w-0` 防止长路径撑破。

## 7. 错误与边界

| 场景 | 行为 |
|---|---|
| 文件夹接口失败 | 左栏显示错误 + 重试；主列表按当前 folder（或全部）继续工作 |
| `cwd` 为 NULL/空 | 归「未归类」，可筛选；URL `?folder=` |
| 31+ 文件夹 | 左栏滚动；不做虚拟化 |
| 数百个文件夹 | 本期不做侧栏搜索；后续按需加 |
| folder 与 repo 叠加无结果 | 空状态提示清除仓库筛选 |
| URL 带了不存在的 folder | 列表为空，标题显示原始路径；「全部会话」可返回 |
| 统计接口失败 | 沿用现有行为：统计区隐藏，不影响列表 |
| 分页 | folder 过滤后 keyset 分页不变，跨页不重复 |
| 亮/暗主题 | 变量翻转，不写死颜色 |

## 8. 测试

### 8.1 Go

- `internal/db/folders_test.go`：分组、计数、排序、ACL、空 cwd、未归类。
- `internal/api`：folders 接口鉴权与响应形状；`/api/transcripts?folder=` 过滤、与 repo 叠加、空值；`/api/stats/overview?folder=` 的 mine/team 过滤。
- 现有 `ListVisibleTranscripts` 调用点与测试同步新签名。
- 名称/父目录逻辑在前端（D10），Go 侧不重复实现，也不写重复测试。

### 8.2 前端

- `web/test/folder.test.ts`（bun test）：名称/父目录/未归类/主目录/盘符根/ZCode workspace UUID/POSIX 路径。
- `tsc --noEmit` + `vite build`。
- 手工验收：31 个文件夹、点选过滤、统计跟随、刷新保持、仓库叠加、窄屏下拉、亮/暗主题、未归类。

## 9. 实施顺序

1. migration 0008 + `db.ListVisibleFolders` + `ListVisibleTranscripts` folder 参数 + 测试。
2. `GET /api/transcripts/folders` handler/路由；stats folder 过滤 + 测试。
3. 前端 `types.ts`、`lib/folder.ts` + bun 测试、`FolderSidebar` 组件。
4. `List.tsx` 两栏布局、URL 状态、统计 prop、行内目录名、空状态；`StatsCards` 接 folder。
5. `tsc`/build、Go 全量测试、手工验收；更新 `USAGE.md` §4.3 的文字与截图。

## 10. 验收清单

- [ ] 左栏显示 31 个文件夹，计数之和 = 全部可见会话数；「全部会话」置顶。
- [ ] 点 `AI-Chat`：列表 78 条、统计卡片跟随、URL 为 `?folder=~%5CIdeaProjects%5CAI-Chat`。
- [ ] 刷新页面仍停在 `AI-Chat`；浏览器后退回到上一个选择。
- [ ] 「全部会话」恢复全局列表与全局统计。
- [ ] 仓库下拉与文件夹叠加生效；无结果时出现「清除仓库筛选」。
- [ ] 空 cwd 的会话出现在「未归类」，`?folder=` 可筛选。
- [ ] 窄屏（<1024px）左栏隐藏，TopNav 出现项目下拉。
- [ ] 亮/暗主题下选中态、边框、文字对比度正常。
- [ ] 文件夹接口失败时主列表仍可用，左栏可重试。
