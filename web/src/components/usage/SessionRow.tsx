// 统计页的会话明细行（下钻明细与两个榜单共用）。会话没有标题，也不显示会话号：来源徽标、
// 模型、目录、开始时间和几个计数，点行进会话详情页——与会话列表页一致。

import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import type { UsageSession } from "../../types";
import { folderName } from "../../lib/folder";
import { formatDateTime, transcriptAuthorLabel } from "../../lib/format";
import SourceBadge from "../SourceBadge";

export default function SessionRow({
  s,
  showUser,
  trailing,
}: {
  s: UsageSession;
  showUser: boolean; // 管理范围的榜单要标出归属人
  trailing?: ReactNode; // 榜单的排名依据
}) {
  return (
    <Link
      to={`/t/${s.id}`}
      className="flex items-center gap-3 rounded-md px-2 py-1.5 text-xs transition-colors hover:bg-zinc-800/60"
    >
      <SourceBadge source={s.source} />
      <span className="min-w-0 flex-1 truncate text-zinc-200">{s.model ?? "未知模型"}</span>
      {showUser && (s.username || s.deviceName) && (
        <span className="shrink-0 text-zinc-500">
          {s.username?.trim()
            ? `@${s.username}`
            : transcriptAuthorLabel(s.username, s.deviceName)}
        </span>
      )}
      <span className="hidden min-w-0 max-w-48 shrink-0 truncate text-zinc-600 md:inline" title={s.cwd ?? ""}>
        📁 {folderName(s.cwd ?? "")}
      </span>
      <span className="hidden shrink-0 text-zinc-500 lg:inline">{formatDateTime(s.createdAt)}</span>
      <span className="shrink-0 text-zinc-500">
        消息 {s.messageCount} · 工具 {s.toolCount} · 压缩 {s.compactionCount}
      </span>
      {trailing && <span className="shrink-0 text-zinc-300">{trailing}</span>}
    </Link>
  );
}
