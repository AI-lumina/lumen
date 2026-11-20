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
