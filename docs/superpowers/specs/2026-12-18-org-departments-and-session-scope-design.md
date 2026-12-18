# 多级树形部门与会话工作台多维视角设计

**日期**：2026-12-18　　**状态**：设计已确认（部门负责人可见子部门只读会话与统计；单主部门 + 未绑定设备预归属；M1→M5 全部落地）
**前置**：lumen 会话工作台可折叠项目文件夹树（`SessionsLayout` / `FolderSidebar`）、设备优先采集（0019 迁移）、统计页（`/stats`）、管理后台（`/admin`）
**一句话**：引入支持任意层级的多级树形部门与部门负责人机制，在会话工作台通过「视角切换器 + 可搜索级联选择器」解耦组织维度与目录树，让 100+ 人、数十个部门规模下的会话浏览、权限隔离、后台维护与统计观察一次到位。

---

## 1. 背景与规模约束

当团队规模达到 **100+ 成员、数十个多级部门**，并叠加**未绑定设备**采集时，当前会话页存在三个结构性瓶颈：

1. **目录混杂与串台**：`ListVisibleFolders` 直接 `GROUP BY cwd`，把全团队和未绑定设备的路径平铺混在一起；不同人本机同名路径（如 `~\IdeaProjects\lumen`）会被合并到同一文件夹下。
2. **多级纯树不可用**：如果直接做成 `部门 → 成员/设备 → 文件夹 → 会话` 四层树，100+ 人 × 每人 10~30 个目录会产生 1,000~3,000 个文件夹节点，在 288px 窄侧栏中缩进过深、滚动成本极高。
3. **日常视角与管理视角冲突**：90% 的日常场景下，成员（包括管理员自己）只想干净地看「我的会话」；只有在巡检、协同或排查未绑定设备时，才需要切到特定部门、成员或设备。

---

## 2. 一页核心结论

- **架构解耦**：把「组织 / 人 / 设备 / 项目」抽离到侧栏顶部的 **视角切换器（Scope Tabs + 可搜索级联选择器）**，左侧树始终保持清爽的 **两层结构（`项目文件夹 → 会话`）**，彻底避免四层深缩进。
- **默认聚焦**：会话页默认落在 **「我的」** 视角，个人体验零噪音；未登录设备态自动隐藏视角切换器。
- **多级树形部门**：新增 `0020_departments.sql`（`departments` 自引用父子表 + `department_managers` 部门负责人表 + `users.department_id` + `devices.department_id`），使用 SQLite `WITH RECURSIVE` 实时展开任意层级子孙部门，移动部门支持防环校验。
- **权限唯一谓词**：继续坚持 `TranscriptCanSeeSQL` 为唯一可见性出口。可选支持「部门负责人自动拥有所管辖部门及其子部门的会话与统计查看权」（不授予站点管理员账号管理权）。
- **三位一体联动**：同一套多级部门树同时驱动 **会话工作台**、**管理后台（支持路径快建与批量调部门）** 与 **统计页（`/stats` 按部门汇总及下钻）**。

---

## 3. 数据模型设计（Migration `0020_departments.sql`）

### 3.1 表结构

```sql
-- 1. 多级树形部门表（邻接表 + 同级唯一名称约束）
CREATE TABLE departments (
  id          TEXT PRIMARY KEY,
  parent_id   TEXT REFERENCES departments(id) ON DELETE RESTRICT,
  name        TEXT NOT NULL,
  sort_order  INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX idx_departments_parent ON departments(parent_id, sort_order, name);
CREATE UNIQUE INDEX idx_departments_root_name
  ON departments(name) WHERE parent_id IS NULL;
CREATE UNIQUE INDEX idx_departments_child_name
  ON departments(parent_id, name) WHERE parent_id IS NOT NULL;

-- 2. 部门负责人（多对多：一个部门可配多位负责人，一人也可管多个部门）
CREATE TABLE department_managers (
  department_id TEXT NOT NULL REFERENCES departments(id) ON DELETE CASCADE,
  user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at    INTEGER NOT NULL,
  PRIMARY KEY (department_id, user_id)
);
CREATE INDEX idx_dept_managers_user ON department_managers(user_id);

-- 3. 成员主部门（纵向汇报归属；横向跨部门协作继续由 projects 承载）
ALTER TABLE users ADD COLUMN department_id TEXT REFERENCES departments(id) ON DELETE SET NULL;
CREATE INDEX idx_users_department ON users(department_id);

-- 4. 未绑定设备预归属部门（设备绑定到用户后，统计/筛选以用户部门为准）
ALTER TABLE devices ADD COLUMN department_id TEXT REFERENCES departments(id) ON DELETE SET NULL;
CREATE INDEX idx_devices_department ON devices(department_id);
```

### 3.2 关键约束与算法

- **子孙部门展开**：通过 SQLite 递归 CTE 展开指定部门（或某负责人管辖的全部部门）子树：
  ```sql
  WITH RECURSIVE sub_depts(id) AS (
    SELECT id FROM departments WHERE id = ?
    UNION ALL
    SELECT d.id FROM departments d JOIN sub_depts s ON d.parent_id = s.id
  )
  SELECT id FROM sub_depts
  ```
  几十至几百个部门在 SQLite 内存递归中耗时 < 0.2ms，无需维护易漂移的手工 `path` 字段。
- **移动防环**：修改 `parent_id` 时，检查新 `parent_id` 不能等于自身，也不能出现在自身 `sub_depts` 集合内；最大层级防御上限设 16 层。
- **删除保护**：存在子部门时拒绝删除（返回 `409 department_has_children`）；存在成员或设备时，支持传入 `reassignTo`（目标部门 id，空串表示置为未分配），事务内完成迁移后再删部门。
- **路径快建（面向数十个部门的初始化效率）**：支持管理员批量输入多行路径（如 `技术中心/支付部/结算组`），服务端按 `/` 逐级幂等创建缺失节点，1 分钟完成整棵公司组织树搭建。

---

## 4. 权限与可见性模型

- **核心原则**：所有会话列表、文件夹分组、概览统计、使用统计继续统一经由 `TranscriptCanSeeSQL`（以及配套的部门子树谓词），绝不出现列表看得见但详情 404 的口径漂移。
- **两种权限策略（评审确认后定稿）**：
  1. **策略 A（部门负责人可见下属，推荐）**：
     - 站点 `admin`：全站可见（含未绑定设备）。
     - `department_managers` 中的负责人：自动拥有所负责部门**及其全部子部门**下成员会话（以及归属到该子树的未绑定设备会话）的**只读查看权**与 `/stats` 部门统计查看权（仍遵守全局 `session_visibility_since_ms` 规则，且无权删除/修改他人账号或分享他人会话）。
     - 普通成员：维持现有规则（本人 + `repo_acl` + `project.link_consent` + `session_shares`）。
  2. **策略 B（纯组织标签）**：
     - 部门仅用于组织归类与筛选聚合，不扩展会话可见性（只有 `admin` 能按部门看全员，普通成员只过滤自己原本可见的会话）。

---

## 5. 后端 API 规划

### 5.1 部门管理接口

| 方法与路径 | 权限 | 说明 |
|---|---|---|
| `GET /api/departments` | 已登录用户 | 返回完整部门树/扁平节点列表（含 `id, parentId, name, sortOrder, directUsers, totalUsers, directUnboundDevices, totalUnboundDevices, managers`） |
| `POST /api/admin/departments` | admin | 创建单个部门 `{ parentId?, name, sortOrder? }` |
| `POST /api/admin/departments/batch-paths` | admin | 按路径批量幂等建树 `{ paths: ["技术中心/支付部/结算组", ...] }` |
| `PATCH /api/admin/departments/{id}` | admin | 更新名称、排序或移动 `parentId`（含防环校验） |
| `DELETE /api/admin/departments/{id}` | admin | 删除部门（可选 `?reassignTo=<deptId\|__unassigned__>`） |
| `PUT /api/admin/departments/{id}/managers` | admin | 覆盖设置该部门负责人 `{ userIds: [...] }` |
| `PUT /api/admin/users/{id}/department` | admin | 设置单个成员部门 `{ departmentId: string \| null }` |
| `POST /api/admin/users/batch-department` | admin | 批量设置成员部门 `{ userIds: [...], departmentId: string \| null }` |
| `PUT /api/admin/devices/{id}/department` | admin | 设置设备归属部门 `{ departmentId: string \| null }` |

### 5.2 会话工作台视角目录接口

- **`GET /api/transcripts/scopes`**（已登录用户，按 `TranscriptCanSeeSQL` 严格过滤）：
  返回当前用户有权切换的所有视角摘要，前端用于秒级搜索与展示计数：
  ```json
  {
    "mineSessions": 42,
    "sharedSessions": 318,
    "managedDepartmentIds": ["dept-pay"],
    "departments": [
      { "id": "dept-tech", "parentId": null, "name": "技术中心", "sessions": 280, "members": 45, "unboundDevices": 3 }
    ],
    "users": [
      { "id": "u1", "username": "alice", "displayName": "张爱丽", "departmentId": "dept-pay", "sessions": 48, "lastActivity": 1796725815249 }
    ],
    "unboundDevices": [
      { "id": "d1", "name": "BuildPC-01", "platform": "windows", "departmentId": "dept-pay", "sessions": 9, "lastActivity": 1796725815000 }
    ],
    "projects": [
      { "id": "p1", "name": "Lumen v1", "sessions": 64 }
    ]
  }
  ```

### 5.3 会话 / 文件夹 / 概览统计过滤扩展（向后兼容）

以下三个接口统一支持同一组可选查询参数（不传时行为与现有一致）：
- `GET /api/transcripts/folders`
- `GET /api/transcripts`
- `GET /api/stats/overview`

新增统一过滤参数：
- `scope`：`mine`（仅本人）| `shared`（仅他人/外部可见）| `all`（全部可见，缺省）
- `department`：部门 id（匹配该部门及所有子部门下成员 + 归属该子树的未绑定设备）；特殊值 `__unassigned__` 表示未分配部门
- `ownerUser`：精确按某位用户的 `user_id` 过滤
- `ownerDevice`：精确按某台未绑定设备的 `device_id`（`user_id IS NULL`）过滤
- `project`：精确按归属某协作项目过滤

### 5.4 统计页 `/api/stats/usage*` 扩展

- `scope` 枚举从 `me | team | project` 扩展为 `me | team | department | project`。
- `scope=department&department=<id>`：按该部门及所有子部门聚合活跃度、趋势、任务交付与成员表；站内 `admin` 可选任意部门，部门负责人可选自己管辖的部门（含子部门）。
- `UsageMember` 新增 `departmentId` 与 `departmentPath`，成员表支持展示与按部门筛选。

---

## 6. 前端交互设计

### 6.1 会话工作台（`SessionsLayout` + `ScopePicker` + `FolderSidebar`）

1. **顶部一级视角分段器**（可见归属者 ≤ 1 或设备态时自动隐藏）：
   - **`我的`**（默认选中）：左侧只展示本人项目文件夹树，清爽零干扰。
   - **`团队 / 设备`**：展示下方的可搜索级联选择器（`ScopePicker`），默认展示「全部可见」或上次选中的目标（支持 URL 参数持久化 `?scope=team&dept=...&user=...&device=...&project=...`）。
2. **可搜索级联选择器（`ScopePicker`）**：
   - 点击当前视角条弹出浮层，顶部自带防抖搜索框（支持按部门全路径、姓名、用户名、设备名、项目名实时过滤）。
   - 顶部保留「最近查看」快捷胶囊（`localStorage` 存最近 5 个切换目标）。
   - 4 个切换页签：
     - **部门**：多级可折叠部门树，显示含子部门会话数；点击部门直接选中该部门范围。
     - **成员**：带部门路径副标题与会话数，支持秒搜 100+ 人。
     - **未绑定设备**：清晰标注 `未绑定` + 平台 + 归属部门（如有）+ 会话数。
     - **项目**：已有协作项目列表，点击即聚焦该项目会话目录。
3. **部门视角下的二级快速下钻**：
   - 选中某个部门时，侧栏文件夹上方出现紧凑的「成员/设备快筛」条（支持 `全部` + 部门内成员快速切换），点具体人即可瞬间隔离成该成员专属的 2 层目录树，避免同名目录混淆。
4. **左侧目录树保持两层不变**：
   - 沿用现有可折叠 `项目文件夹 → 会话列表`、点击进 `/t/:id` 详情、右键关联任务与分享。

### 6.2 管理后台（`/admin`）

1. **新增「部门」Tab（`/admin?tab=departments`）**：
   - 左栏：多级部门树（新建根/子部门、路径批量快建弹窗、重命名、移动父部门、设置部门负责人、删除与成员迁移）。
   - 右栏：选中部门的详情（路径面包屑、直属/含子部门统计、负责人配置、直属成员列表、归属未绑定设备列表、**「批量分配成员」弹窗**）。
2. **「用户」Tab 增强**：
   - 增加「部门」列（支持行内快速切换部门）、顶部按部门树筛选、多选勾选框 + 顶部「批量调整部门」动作栏。
3. **「客户端」Tab 增强**：
   - 未绑定设备卡片/行支持展示与指派所属部门。

### 6.3 统计页（`/stats`）

- 顶部范围分段器新增「部门」入口 + 部门树选择器；成员表新增「部门」列，实现从部门总览一路下钻到成员会话。

---

## 7. 分阶段实施路线（Milestones）

| 阶段 | 交付内容 | 独立验收标准 |
|---|---|---|
| **M1 部门数据层与管理 API** | `0020_departments.sql`、`internal/db/departments.go`、部门 CRUD / 路径批量建树 / 防环移动 / 负责人 / 批量调部门 API + 完整 Go 单测 | 多级建树、移动防环、迁移删除、递归子树查询全绿 |
| **M2 管理后台多级部门 UI** | `/admin?tab=departments` 多级树与批量分人 UI；用户 Tab 与客户端 Tab 接入部门列与批量分配 | 100+ 人可通过路径快建 + 批量勾选在 2 分钟内完成归组 |
| **M3 会话/文件夹/概览多维过滤与权限** | `GET /api/transcripts/scopes`、`folders/transcripts/stats/overview` 统一支持 `scope/department/ownerUser/ownerDevice`、部门负责人可见性（按确认结果）+ Go ACL 矩阵测试 | 同名路径跨人不串台；部门查询正确包含子孙部门；权限不越界 |
| **M4 会话工作台视角切换器** | `ScopePicker`（部门树/成员/未绑定设备/项目搜索 + 最近查看）、默认「我的」视角、部门内成员快筛、URL 状态同步 + 前端单测 | 百人规模下毫秒级定位任意部门/成员/未绑定设备并展开会话树 |
| **M5 统计页部门维度联动** | `/api/stats/usage*` 新增 `department` 范围 + 前端 `/stats` 部门树选择与成员部门列 + 端到端回归测试 | 管理员与部门负责人均可按多级部门观察 AI 使用与交付指标 |
