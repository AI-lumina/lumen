// 同步到本地（PullDialog 的纯逻辑）：错误码 → 人话、目录建议原因 → 标签。
// 错误码出自 internal/pull/errors.go 与壳的本机端点（uiconsole/pull.go）。

import { ApiError } from "../api";

/** 目录建议的原因（internal/pull 的 Suggestion.reason）。 */
export function reasonLabel(reason: string): string {
  return reason === "own-path" ? "会话原目录" : "同一仓库";
}

/** 同步失败时给人看的一句话：端点带了人话就用它，已知错误码给固定文案。 */
export function describePullError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "同步失败";
  }
  if (err.humanMessage) return err.humanMessage;
  const known: Record<string, string> = {
    not_found: "会话不存在或无权查看",
    not_logged_in: "登录已失效，请重新登录",
    source_unsupported: "只支持 Codex 会话",
    dir_not_found: "目录不存在：请选一个本机上已有的目录",
    codex_home_missing: "本机没有检测到 Codex：先打开一次 Codex 再同步",
    too_large: "会话太大，超过 64 MB 上限",
    empty_transcript: "这条会话里没有可同步的消息",
    already_exists: "目标文件已存在，没有覆盖：请重试",
    server_unreachable: "连不上服务器",
    not_configured: "这个构建没有接上同步功能",
  };
  return known[err.code] ?? err.describe();
}
