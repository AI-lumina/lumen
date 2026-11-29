// 与后端 JSON 字段一一对应的类型（internal/transcript/types.go、internal/db/queries.go、
// internal/api/read_handlers.go）。字段改动必须两侧同步。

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
  username: string; // owner 用户名（JOIN 填充）
}

export interface RepoRow {
  id: string;
  repo: string;
  lastActivity: number | null;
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

// ---- admin（internal/api/admin_handlers.go）----

// GET /api/admin/users → handleAdminListUsers（adminUserRow）
export interface AdminUserRow {
  id: string;
  username: string;
  displayName: string;
  email: string | null;
  role: "admin" | "member";
  createdAt: number; // unix 毫秒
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
  description?: string; // skill
  size?: number; // skill，字节
  fileCount?: number; // skill
  transport?: string; // mcp：stdio | http | sse
  command?: string; // mcp：可执行文件名
  secrets?: string[]; // mcp：需要录入的密钥槽名
  hasLeftover?: boolean; // mcp：有像密钥、却无法自动变成槽的值
  devices: CatalogDeviceRef[];
}

// GET /api/shares/catalog → handleShareCatalog
export interface CatalogView {
  devices: Device[];
  skills: CatalogEntry[];
  mcps: CatalogEntry[];
}

// GET /api/shares 的行（db.ShareRow 的 JSON 投影；ListSharesForUser 按
// ShareCanSeeSQL 过滤——含自己的 private 分享）。资源库「共享」tab 与
// 「我的」tab 的已发布判断共用。
export interface ShareRow {
  id: string;
  kind: "skill" | "mcp";
  name: string;
  ownerUsername: string;
  visibility: string;
  shared: boolean;
  currentVersion: number;
  updatedAt: number;
}

// GET /api/shares/drafts 的行（db.DraftListRow 的 JSON 投影）。资源库
// 「我的」tab 的草稿确认卡用；S3 的导入预览可复用 definition/secrets。
export interface DraftRow {
  id: string;
  shareId: string; // 空串 = 新分享的草稿
  kind: "skill" | "mcp";
  name: string;
  deviceId: string;
  state: "pending" | "ready" | "failed";
  definition?: string; // 打包时的定义原文（JSON 串），完整预览渲染在 S3
  secrets?: string; // JSON 数组串：MCP 是槽名清单
  error?: string;
}

// 一台设备上一条分享的安装状态（GET /api/shares 的 installs 段；S3）。
export interface InstallStatus {
  shareId: string;
  deviceId: string;
  deviceName: string;
  version: number;
  state: "ok" | "modified" | "missing" | "needs_secret" | "conflict" | "source_revoked";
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
// 导入确认框的数据源：MCP 展示 command/args/url 与密钥槽；skill 另取 preview。
export interface ShareVersion {
  kind: "skill" | "mcp";
  name: string;
  version: number;
  contentSha: string;
  archiveSha?: string;
  definition: string;
  secrets: string[];
  size: number;
}
