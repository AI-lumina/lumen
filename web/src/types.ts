// 与后端 JSON 字段一一对应的类型（internal/transcript/types.go、internal/db/queries.go、
// internal/api/read_handlers.go、internal/task/types.go）。字段改动必须两侧同步。

// Message：六种消息形态共用的扁平联合（按 type 判别）。
export type MessageType =
  | "user"
  | "agent"
  | "thinking"
  | "tool-call"
  | "command"
  | "compaction-summary";

export interface ImageRef {
  sha256: string;
  mediaType: string;
}

export interface Message {
  type: MessageType;
  text?: string;
  variant?: string; // user 消息的 variant === "steering" 表示中途引导
  toolName?: string;
  // 工具 input/output 是按 toolName 解释的任意 JSON
  input?: unknown;
  output?: unknown;
  error?: string;
  images?: ImageRef[];
  timestamp?: string;
  model?: string;
}

export interface TokenUsage {
  inputTokens: number;
  cachedInputTokens: number;
  outputTokens: number;
  reasoningOutputTokens: number;
  totalTokens: number;
}

export interface GitContext {
  repo?: string;
  branch?: string;
  relativeCwd?: string;
}

export interface UnifiedTranscript {
  v: number;
  id: string;
  source: string;
  timestamp: string;
  model?: string;
  cwd?: string;
  git?: GitContext;
  blendedTokens: number;
  costUsd: number;
  messageCount: number;
  toolCount: number;
  userMessageCount: number;
  filesChanged: number;
  linesAdded: number;
  linesRemoved: number;
  tokenUsage: TokenUsage;
  messages: Message[];
}

// task.TaskRef：会话已挂到的任务的最小引用。
export interface TaskRef {
  id: string;
  title: string;
  status: TaskStatus;
}

// TranscriptRow：transcripts 表读模型（列表/详情共用）。
export interface TranscriptRow {
  id: string;
  repoId: string | null;
  userId: string;
  transcriptId: string;
  source: string;
  sha256: string;
  model: string | null;
  cwd: string | null;
  blendedTokens: number;
  costUsd: number;
  messageCount: number;
  toolCount: number;
  userMsgCount: number;
  filesChanged: number;
  linesAdded: number;
  linesRemoved: number;
  inputTokens: number;
  cachedInputTokens: number;
  outputTokens: number;
  reasoningTokens: number;
  totalTokens: number;
  createdAt: number; // unix 毫秒
  updatedAt: number;
  username: string; // owner 用户名（JOIN 填充；未绑定设备采集的会话为空串）
  deviceName?: string; // 来源设备名（未绑定会话时用于兜底展示）
  // 只有按项目过滤的列表（?project=）才带：这条会话在本项目里已挂到的任务。
  // 没挂任务的行没有这个键（服务端 omitempty）。
  tasks?: TaskRef[];
}

export interface RepoRow {
  id: string;
  repo: string;
  lastActivity: number | null;
  createdAt: number;
}

// GET /api/transcripts/folders → handleListFolders（db.FolderGroup）
export interface FolderGroup {
  key: string;
  path: string;
  sessions: number;
  mine: number; // 其中当前用户上传的会话数（决定是否显示「分享此文件夹」）
  tokens: number;
  lastActivity: number;
}

// ---- 会话分享（internal/api/session_share_handlers.go）----
// GET /api/users/directory → 分享对象选择用的最小用户目录（排除自己）
export interface DirectoryUser {
  id: string;
  username: string;
  displayName: string;
}

// GET/POST /api/session-shares → db.SessionShareRow；grantee 缺省 = 全体成员
export interface SessionShareGrant {
  id: string;
  scope: "session" | "folder";
  transcriptId?: string;
  folder?: string;
  everyone: boolean;
  grantee?: DirectoryUser;
  createdAt: number;
}

// 详情响应 = TranscriptRow 平铺字段 + 落盘 UnifiedTranscript JSON + commits
// （read_handlers.go handleGetTranscript）。
export interface TranscriptDetail extends TranscriptRow {
  transcript: UnifiedTranscript;
  commits: CommitItem[];
}

// read_handlers.go commitJSON
export interface CommitItem {
  id: string;
  repoPath: string;
  sha: string | null;
  title: string | null;
  branch: string | null;
  committedAt: number | null;
}

// GET/PUT /api/admin/visibility-window → internal/api/visibility_handlers.go。
// sinceMs = 查看时间下限（unix 毫秒；null = 未设置）；visibleSessions 按 sinceMs 统计。
export interface VisibilityWindowInfo {
  sinceMs: number | null;
  totalSessions: number;
  visibleSessions: number;
}

// ---- admin（internal/api/admin_handlers.go）----

// GET /api/admin/users → handleAdminListUsers（adminUserRow）
export interface AdminUserRow {
  id: string;
  username: string;
  displayName: string;
  email: string | null;
  role: "admin" | "member";
  departmentId?: string | null;
  departmentPath?: string;
  createdAt: number; // unix 毫秒
}

// ---- 多级树形部门（internal/db/departments.go、internal/api/department_handlers.go）----

export interface DepartmentNode {
  id: string;
  parentId: string | null;
  name: string;
  path: string;
  depth: number;
  sortOrder: number;
  directUsers: number;
  totalUsers: number;
  directUnboundDevices: number;
  totalUnboundDevices: number;
  managers: UserRef[];
  createdAt: number;
  updatedAt: number;
}

export interface DepartmentsResponse {
  departments: DepartmentNode[];
  managedDepartmentIds: string[];
}

// GET /api/transcripts/scopes → 会话工作台视角切换器汇总（internal/db/transcript_scopes.go）
export interface ScopeDepartment {
  id: string;
  parentId: string | null;
  name: string;
  path: string;
  depth: number;
  sessions: number;
  members: number;
  unboundDevices: number;
}

export interface ScopeUser {
  id: string;
  username: string;
  displayName: string;
  departmentId?: string | null;
  departmentPath?: string;
  sessions: number;
  lastActivity: number;
}

export interface ScopeDevice {
  id: string;
  name: string;
  platform: string;
  departmentId?: string | null;
  departmentPath?: string;
  sessions: number;
  lastActivity: number;
}

export interface ScopeProject {
  id: string;
  name: string;
  sessions: number;
}

export interface TranscriptScopes {
  mineSessions: number;
  sharedSessions: number;
  totalSessions: number;
  unassignedSessions: number;
  managedDepartmentIds: string[];
  departments: ScopeDepartment[];
  users: ScopeUser[];
  unboundDevices: ScopeDevice[];
  projects: ScopeProject[];
}

// GET /api/admin/acl → handleAdminGetACL（aclUserRow / aclRepoRow，grants 为 [uid,rid] 对）
export interface AclUserRow {
  id: string;
  username: string;
  role: "admin" | "member";
}

export interface AclRepoRow {
  id: string;
  repo: string;
  lastActivity: number | null;
}

export interface AclMatrix {
  users: AclUserRow[];
  repos: AclRepoRow[];
  grants: [string, string][];
}

// ---- 分享：设备与清单（internal/share/wire.go、internal/api/share_handlers.go）----

// 设备：一个 lumen 客户端的 token 对应一台（GET /api/devices、catalogView.devices）
export interface Device {
  id: string;
  name: string;
  platform: string;
  version: string;
  agents: string[]; // 检测到的受支持 agent：claude | codex
  catalogEnabled: boolean; // 设备上的清单上报开关（只读镜像，用 CLI 关闭）
  autoSyncOwn: boolean;
  lastSeenAt: number; // unix 毫秒
  createdAt: number;
}

// 一份内容在某台设备上的位置
export interface CatalogDeviceRef {
  deviceId: string;
  itemKey: string;
}

// 归并后的清单条目。只有元数据；同一份内容在几台设备上就是一个条目。
export interface CatalogEntry {
  name: string;
  contentSha: string;
  validName: boolean; // 名字能否用于分享
  nameClash: boolean; // 某台设备上另有同名而不同内容的条目
  description?: string;
  size?: number; // 字节
  fileCount?: number;
  problem?: string; // 进不了清单的原因（目录里有链接、超过体积上限……）；此时没有内容指纹
  devices: CatalogDeviceRef[];
}

// GET /api/shares/catalog → handleShareCatalog
export interface CatalogView {
  devices: Device[];
  skills: CatalogEntry[];
}

// GET /api/shares 的行（db.ShareRow 的 JSON 投影；ListSharesForUser 按
// ShareCanSeeSQL 过滤——含自己的 private 分享）。资源库「共享」tab 与
// 「我的」tab 的已发布判断共用。
export interface ShareRow {
  id: string;
  kind: "skill"; // MCP 分享已移除；旧服务端可能仍返回别的值，按不存在处理
  name: string;
  ownerUsername: string;
  visibility: string;
  shared: boolean;
  currentVersion: number;
  contentSha?: string; // 当前版本的内容指纹；旧服务端不返回
  updatedAt: number;
}

// GET /api/shares/drafts 的行（db.DraftListRow 的 JSON 投影）。资源库
// 「我的」tab 的草稿确认卡用。
export interface DraftRow {
  id: string;
  shareId: string; // 空串 = 新分享的草稿
  kind: "skill";
  name: string;
  deviceId: string;
  state: "pending" | "ready" | "failed";
  error?: string;
}

// 一台设备上一条分享的安装状态（GET /api/shares 的 installs 段；S3）。
export interface InstallStatus {
  shareId: string;
  deviceId: string;
  deviceName: string;
  version: number;
  state: "ok" | "partial" | "modified" | "missing" | "needs_secret" | "conflict" | "source_revoked";
}

// 指令状态（GET /api/jobs/{id}，导入后的行内轮询）。
export interface DeviceJobStatus {
  id: string;
  kind: string;
  shareId: string;
  state: "pending" | "done" | "failed" | "expired";
  status?: string;
  detail?: string;
}

// 一个分享版本的完整定义（GET /api/shares/{kind}/{id}/versions/{v}），
// 导入确认框先探一次可读性；正文展示走 preview 的 SKILL.md。
export interface ShareVersion {
  kind: "skill"; // MCP 分享已移除
  name: string;
  version: number;
  contentSha: string;
  archiveSha?: string;
  definition: string;
  secrets: string[];
  size: number;
}

// ---- 协作：项目与任务（internal/task/types.go；协作设计 2026-12-03 §5.2/§12.6）----
// 字段改动必须与 Go 侧同步；这里只放 wire 类型，展示映射在 lib/collab.ts。

// task.Status
export type TaskStatus = "todo" | "doing" | "paused" | "done";

// task.Priority
export type TaskPriority = "low" | "normal" | "high" | "urgent";

// task.Deliverable：声明的交付物（路径与命名必须写明）。
export interface Deliverable {
  path: string;
  note?: string;
}

// task.UserRef：对用户的公开引用（处理人、创建者、评论作者、事件 actor）。
export interface UserRef {
  id: string;
  username: string;
  displayName: string;
}

// task.RepoRef：项目关联仓库。
export interface RepoRef {
  id: string;
  repo: string;
}

// task.Member：项目成员（UserRef + role/addedAt）。role 是项目内角色。
export interface ProjectMember {
  id: string;
  username: string;
  displayName: string;
  role: "admin" | "member";
  addedAt: number;
}

// task.ACLGap：成员 × 项目仓库有没有仓库 ACL（D12 缺口，只给项目管理员）。
export interface ACLGap {
  userId: string;
  username: string;
  repo: string;
  hasAcl: boolean;
}

// task.ProjectFolder：一条「成员的文件夹 ↔ 项目」关联（设计见 0010 迁移与
// internal/db/project_folders.go）。该成员在这个目录下上传的会话归属项目——按人，不按路径。
export interface ProjectFolder {
  id: string;
  user: UserRef;
  folder: string; // 与 FolderGroup.key 同一个值；"" = 未归类
  sessions: number; // 该成员在这个目录下的会话总数（不按观看者的可见性过滤）
  createdAt: number; // unix 毫秒
}

// task.ProjectSummary：GET /api/projects 的行。counts 是四状态的任务计数；
// role 是调用者的角色（admin/member/site_admin，站点 admin 不是成员也可见全部项目）。
export interface ProjectSummary {
  id: string;
  name: string;
  description: string;
  role: "admin" | "member" | "site_admin";
  counts: Record<TaskStatus, number>;
  archivedAt: number | null;
  updatedAt: number;
}

// task.Project：GET /api/projects/{id} 的响应。这里的 role 对站点 admin 也是
// "admin"（ProjectRole 把两者都归一成 admin，acl.go）；aclGaps 只在 role=admin 时返回。
export interface Project {
  id: string;
  name: string;
  description: string;
  goal: string;
  linkConsent: boolean;
  role: "admin" | "member";
  members: ProjectMember[];
  repos: RepoRef[];
  folders: ProjectFolder[];
  counts: Record<TaskStatus, number>;
  aclGaps?: ACLGap[];
  createdAt: number;
  updatedAt: number;
  archivedAt: number | null;
}

// task.TaskSummary：列表与看板用的摘要（不含正文/验收/交付物）。
// sessionCount / lastActivityAt / sources 是读取时算的派生字段。
// startAt：开始日期（毫秒，可空），语义与 dueAt 完全一致；Go 侧带 omitempty——
// 为空时 JSON 里整字段缺席（undefined），所以是可选字段，前端按 falsy 判断。
export interface TaskSummary {
  id: string; // 任务号，形如 T-5
  projectId: string;
  projectName: string;
  title: string;
  status: TaskStatus;
  priority: TaskPriority;
  labels: string[];
  assignee: UserRef | null;
  repo: RepoRef | null;
  branch: string;
  startAt?: number | null;
  dueAt: number | null;
  createdBy: UserRef | null;
  createdAt: number;
  updatedAt: number;
  doneAt: number | null;
  deletedAt: number | null;
  sessionCount: number;
  lastActivityAt: number;
  sources: string[];
  // 列表行的附件数（后端补齐前的过渡字段：缺省按 0 显示）。
  attachmentCount?: number;
}

// task.Task：任务全文 = 摘要 + 正文三字段。
export interface Task extends TaskSummary {
  body: string;
  acceptance: string;
  deliverables: Deliverable[];
}

// GET /api/tasks/{id} 的响应（api/task_handlers.go handleTaskGet）：任务全文 +
// 最近 50 条评论 + 附件 + 关联会话（只含看得见的）与隐藏数 + 提交。
export interface TaskDetail extends Task {
  comments: Comment[];
  attachments: Attachment[];
  sessions: SessionLink[];
  hiddenSessions: number;
  commits: CommitItem[];
}

// task.Comment
export interface Comment {
  id: string;
  taskId: string;
  author: UserRef | null;
  body: string;
  createdAt: number;
  editedAt: number | null;
}

// task.Attachment
export interface Attachment {
  id: string;
  taskId: string;
  sha256: string;
  name: string;
  mediaType: string;
  size: number;
  uploader: UserRef | null;
  createdAt: number;
}

// task.SessionLink：任务页一条关联会话的摘要。transcriptId 是 transcripts 的
// 行 id（详情页 /t/<id>）；how 取 manual / mcp，以及升级前由任务标记自动挂上的
// marker（历史关联，只读）。
export interface SessionLink {
  transcriptId: string;
  sessionId: string;
  source: string;
  username: string;
  model: string | null;
  cwd: string | null;
  messageCount: number;
  createdAt: number;
  updatedAt: number;
  how: string;
  linkedAt: number;
}

// GET /api/transcripts/{id}/tasks → db.TranscriptTasks：会话侧「关联任务」要的状态。
// owned = 调用者是上传者（只有 TA 能改）；tasks 是当前关联且调用者看得到的任务；
// projects 是会话归属的（未归档）项目及其可挂的任务，仅 owned 时返回。
export interface TranscriptTask extends TaskRef {
  projectId: string;
  projectName: string;
  how: string;
  linkedAt: number; // unix 毫秒
}

export interface ProjectTaskCandidates {
  id: string;
  name: string;
  tasks: TaskRef[];
}

export interface TranscriptTasks {
  owned: boolean;
  tasks: TranscriptTask[];
  projects: ProjectTaskCandidates[];
}

// task.Event：动态的一行。data 按 kind 不同（设计文档 §6.3），前端按需解析。
export interface CollabEvent {
  id: string;
  projectId: string;
  taskId: string | null;
  taskTitle: string | null;
  actor: UserRef | null;
  kind: string;
  data: unknown;
  createdAt: number;
}

// ---- 团队工作台：资产、专家、技能、任务参与人 ----

export type AssetKind = "file" | "link" | "artifact";

// task.Asset：项目资产索引。attachmentId 非空时，下载地址复用任务附件端点。
export interface ProjectAsset {
  id: string;
  projectId: string;
  taskId: string | null;
  taskTitle: string | null;
  attachmentId: string | null;
  kind: AssetKind;
  name: string;
  description: string;
  path: string;
  url: string;
  mediaType: string;
  size: number;
  sha256: string;
  createdBy: UserRef | null;
  createdAt: number;
  updatedAt: number;
}

export interface AssetUpdateInput {
  kind?: AssetKind;
  name?: string;
  description?: string;
  path?: string;
  url?: string;
}

export type ExpertSource = "builtin" | "marketplace" | "custom";

export type ExpertPublishStatus = "draft" | "pending" | "published" | "rejected";

export interface ExpertSkillInfo {
  name: string;
  description?: string;
  skillMdPath?: string;
  hasScripts?: boolean;
  fileCount?: number;
}

export interface ExpertTeamMember {
  id: string;
  name: string;
  profession?: string;
  role?: string;
  agentPath?: string;
}

export interface ExpertBundleManifest {
  skills: ExpertSkillInfo[];
  rules: string[];
  references: string[];
  agents: string[];
  hasScripts?: boolean;
  hasMcpConfig?: boolean;
  fileCount: number;
}

// task.CatalogExpert：GET /api/experts 与 GET /api/experts/{slug} 的统一专家目录投影。
export interface CatalogExpert {
  id?: string;
  slug: string;
  name: string;
  subtitle?: string;
  expertType?: "agent" | "team";
  category: string; // product | engineering | design | data | content | marketing | operations | general
  tags: string[];
  description: string;
  vibe?: string;
  emoji?: string;
  color?: string;
  icon?: string;
  avatarSha256?: string;
  quickPrompts?: string[];
  teamMembers?: ExpertTeamMember[];
  bundleSha256?: string;
  bundleSize?: number;
  bundle?: ExpertBundleManifest;
  source: ExpertSource;
  status?: ExpertPublishStatus;
  reviewNote?: string;
  reviewedBy?: UserRef | null;
  reviewedAt?: number | null;
  usageCount: number;
  author?: UserRef | null;
  provider: string;
  version?: string;
  skills: string[];
  prompt?: string;
  projectId?: string;
  projectName?: string;
  createdAt?: number;
  updatedAt?: number;
}

export interface LocalInstalledExpert {
  slug: string;
  dir: string;
  installedAt: number;
  expert: CatalogExpert;
}

export interface HubExpertInput {
  slug?: string;
  name?: string;
  subtitle?: string;
  category?: string;
  tags?: string[];
  description?: string;
  vibe?: string;
  emoji?: string;
  color?: string;
  icon?: string;
  skills?: string[];
  prompt?: string;
  submit?: boolean;
}

export interface ProjectExpert {
  id: string;
  projectId: string;
  name: string;
  description: string;
  prompt: string;
  provider: string;
  source: ExpertSource;
  version: string;
  runtimeAlias: string;
  icon: string;
  enabled: boolean;
  createdBy: UserRef | null;
  createdAt: number;
  updatedAt: number;
}

export interface ExpertUpdateInput {
  name?: string;
  description?: string;
  prompt?: string;
  provider?: string;
  source?: ExpertSource;
  version?: string;
  runtimeAlias?: string;
  icon?: string;
  enabled?: boolean;
}

export type SkillSource = "builtin" | "marketplace" | "project" | "custom";

export interface ProjectSkill {
  id: string;
  projectId: string;
  name: string;
  slug: string;
  description: string;
  provider: string;
  source: SkillSource;
  version: string;
  icon: string;
  enabled: boolean;
  createdBy: UserRef | null;
  createdAt: number;
  updatedAt: number;
}

export interface SkillUpdateInput {
  name?: string;
  slug?: string;
  description?: string;
  provider?: string;
  source?: SkillSource;
  version?: string;
  icon?: string;
  enabled?: boolean;
}

export type CollaboratorRole = "participant" | "watcher";

export interface TaskCollaborator {
  taskId: string;
  user: UserRef;
  role: CollaboratorRole;
  addedBy: UserRef | null;
  createdAt: number;
}

// task.TaskUpdate：创建与修改任务共用的输入。TS 侧字段缺省（不出现）= 不改；
// assigneeId/repoId/branch 传空串、dueAt/startAt 传 0 表示清空（编辑时全量提交）。
export interface TaskUpdateInput {
  title?: string;
  body?: string;
  acceptance?: string;
  deliverables?: Deliverable[];
  status?: TaskStatus;
  priority?: TaskPriority;
  labels?: string[];
  assigneeId?: string;
  repoId?: string;
  branch?: string;
  startAt?: number;
  dueAt?: number;
}

// task.ProjectUpdate：修改项目的输入，缺省不改。
export interface ProjectUpdateInput {
  name?: string;
  description?: string;
  goal?: string;
  linkConsent?: boolean;
}

// task.ValidationError：400 validation_failed 的 detail 元素（同一字段可有多条）。
export interface ValidationError {
  field: string;
  reason: string;
}

// 400 attachment_rejected 的 detail（redact.CheckAttachment 的 AttachmentRejection）。
export interface AttachmentRejection {
  reason: string;
  line?: number;
}

// ---- 统计页（internal/db/usage_stats.go；设计 2026-12-10 usage-stats §8）----
// 比率类字段在分母为 0 时是 null（Go 侧是指针）；omitempty 省掉的键是 undefined。

export type UsageScopeKind = "me" | "team" | "department" | "project";

// db.UsageMember：成员表的一行。「我的」也是同一行，只是没有 foldersLinked。
export interface UsageMember {
  user: UserRef;
  departmentId?: string | null;
  departmentPath?: string;
  activeDays: number;
  sessions: number;
  prompts: number;
  toolsPerPrompt: number | null;
  compactedSessions: number;
  tasksDone: number;
  onTime: number;
  withDue: number;
  tasksCreated: number;
  tasksCollab: number;
  foldersLinked?: number; // 仅项目范围：在项目里关联的目录数
}

export interface UsageMembers {
  total: number;
  active: number; // activeDays ≥ 1 的行数
  rows: UsageMember[]; // 范围内的全部成员；按人筛选（网址里的 user）时也不变
}

export interface UsageTaskSummary {
  done: number;
  withDue: number;
  onTime: number;
  linkedDone: number;
  sessionsPerDoneTask: number | null;
  cycleMedianDays: number | null;
}

export interface UsageTrendBucket {
  label: string;
  active: number; // 管理范围：桶内活跃成员数；只看一个人（me 或按人筛选）：桶内活跃天数
  sessions: number; // 桶内开始的会话数
  activeSessions: number; // 桶内有活动的会话数：之前开的、桶里还在用的也算
  workMs: number; // 桶内的 agent 工作时长（毫秒）
}

export interface UsageTrend {
  unit: "day" | "week";
  buckets: UsageTrendBucket[];
}

export interface UsageBucket {
  label: string;
  sessions: number;
}

export interface UsageSession {
  id: string;
  transcriptId: string;
  source: string;
  model: string | null;
  cwd?: string;
  username?: string; // 管理范围才有
  deviceName?: string; // 来源设备名（未绑定会话时用于兜底展示）
  createdAt: number;
  updatedAt: number;
  messageCount: number;
  toolCount: number;
  userMsgCount: number;
  compactionCount: number;
  filesChanged: number;
  linesAdded: number;
  linesRemoved: number;
}

export interface UsageTask {
  id: string;
  title: string;
  status: TaskStatus;
  projectId: string;
  projectName: string;
  assignee: UserRef | null;
  dueAt: number | null;
  onTime: boolean | null; // 已完成且有截止日 → true/false，否则 null
  cycleDays: number | null; // 已完成 → 创建到完成的天数
  links: number;
  idleDays: number | null; // 仅「进行中很久」的列表
}

export interface UsageOverview {
  scope: UsageScopeKind;
  days: number;
  from: number;
  to: number;
  me?: UsageMember;
  team?: UsageMembers;
  tasks: UsageTaskSummary;
  trend: UsageTrend;
  lengths: UsageBucket[];
  toolsPerPrompt: UsageBucket[];
  topCompactions: UsageSession[];
  topDeletions: UsageSession[];
}

export interface UsageSessionPage {
  total: number; // 返回给调用者的行数
  hidden: number; // 范围内但无权查看的条数
  sessions: UsageSession[];
}

export interface UsageTaskPage {
  total: number;
  tasks: UsageTask[];
}

// 同步到本地 Codex：壳的本机端点 GET /api/pull/preview 的应答（internal/pull）。
export interface PullSuggestion {
  cwd: string;
  reason: "own-path" | "same-repo"; // 会话原目录 / 本机用过的同仓库目录
}

// 账本里这条会话的同步记录；current=false 表示平台上的会话在同步之后又更新过。
export interface PullSyncedInfo {
  threadId: string;
  path: string;
  cwd: string;
  syncedAt: string;
  current: boolean;
}

export interface PullPreview {
  supported: boolean; // false = 这个来源不支持同步（v1 只做 Codex）
  source: string;
  reason?: string;
  suggestions: PullSuggestion[];
  synced: PullSyncedInfo | null;
  images: number; // 会话里的图片总数（图片不同步）
}

// POST /api/pull 的应答：一次同步的结果。
export interface PullResult {
  threadId: string;
  path: string;
  cwd: string;
  resumeCommand: string; // codex resume <threadId>
  alreadySynced: boolean;
  turns: number;
  messages: number;
  imagesSkipped: number;
  notes: string[];
  syncedAt: string;
}


// GET /api/admin/devices 与 GET /api/admin/devices/{id}/online（管理后台客户端在线监控）
export interface AdminDeviceSummary {
  totalDevices: number;
  onlineDevices: number;
  offlineDevices: number;
  unboundDevices?: number;
  totalMembers: number;
  onlineMembers: number;
  totalOnlineMs: number;
}

export interface AdminDeviceMember {
  user: UserRef;
  totalDevices: number;
  onlineDevices: number;
  online: boolean;
  onlineMs: number;
  todayOnlineMs: number;
  lastSeenAt: number;
}

export interface AdminDeviceRow {
  id: string;
  user: UserRef | null;
  bound?: boolean;
  departmentId?: string | null;
  departmentPath?: string;
  name: string;
  platform: string;
  version: string;
  agents: string[];
  createdAt: number;
  lastSeenAt: number;
  online: boolean;
  currentSessionStartedAt: number | null;
  currentOnlineMs: number;
  todayOnlineMs: number;
  windowOnlineMs: number;
}

export interface AdminDevicesOverview {
  now: number;
  days: number;
  from: number;
  to: number;
  offlineThresholdMs: number;
  summary: AdminDeviceSummary;
  members: AdminDeviceMember[];
  devices: AdminDeviceRow[];
}

export interface DeviceDailyOnline {
  date: string;
  label: string;
  onlineMs: number;
}

export interface DeviceOnlineSessionRow {
  id: number;
  startedAt: number;
  endedAt: number;
  durationMs: number;
  active: boolean;
}

export interface AdminDeviceOnlineDetail {
  now: number;
  days: number;
  from: number;
  to: number;
  device: AdminDeviceRow;
  daily: DeviceDailyOnline[];
  sessions: DeviceOnlineSessionRow[];
}
