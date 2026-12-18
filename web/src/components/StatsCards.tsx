// 统计卡片区：/api/stats/overview 的前端视图。
// 卡片行（会话/tokens/费用/top 模型）+ 7/30 天窗口切换 + admin 的「个人|团队」视图切换
// + daily 柱状图（纯 div，高度按 max 归一，title 含数值）。

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api, isLoginRequiredError, isServerNotConfiguredError } from "../api";
import { formatCost, formatTokens } from "../lib/format";
import {
  appendSessionScopeQuery,
  sessionScopeQueryKey,
  type SessionScopeState,
} from "../lib/session-scope";

// 与 internal/api/stats_handlers.go 的 wire 类型一一对应
interface StatModel {
  model: string;
  sessions: number;
  tokens: number;
  costUsd: number;
}

interface StatDaily {
  date: string;
  sessions: number;
  tokens: number;
}

interface StatRepo {
  repo: string;
  sessions: number;
  tokens: number;
}

interface StatMember {
  username: string;
  sessions: number;
  tokens: number;
  costUsd: number;
}

interface StatsMine {
  sessions: number;
  totalTokens: number;
  costUsd: number;
  topModels: StatModel[];
  daily: StatDaily[];
}

interface StatsTeam {
  sessions: number;
  totalTokens: number;
  costUsd: number;
  activeUsers: number;
  topRepos: StatRepo[];
  topMembers: StatMember[];
  modelBreakdown: StatModel[];
}

interface StatsOverview {
  mine: StatsMine;
  team?: StatsTeam; // 仅 admin（stats_handlers.go team,omitempty）
}

type ViewKind = "mine" | "team";

function Card({
  label,
  value,
  sub,
}: {
  label: string;
  value: string;
  sub?: string;
}) {
  return (
    <div className="min-w-0 rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3">
      <p className="text-xs text-zinc-500">{label}</p>
      <p className="mt-1 truncate text-lg font-semibold text-zinc-100">{value}</p>
      {sub && <p className="truncate text-xs text-zinc-500">{sub}</p>}
    </div>
  );
}

// daily 柱状图：高度按 max 归一，title tooltip 带数值
function DailyBars({ daily }: { daily: StatDaily[] }) {
  if (daily.length === 0) {
    return <p className="text-xs text-zinc-600">窗口内暂无会话</p>;
  }
  const max = Math.max(...daily.map((d) => d.tokens), 1);
  return (
    <div className="flex h-16 items-end gap-1">
      {daily.map((d) => (
        <div
          key={d.date}
          title={`${d.date}：${formatTokens(d.tokens)} tok · ${d.sessions} 会话`}
          className="min-w-1.5 flex-1 rounded-sm bg-sky-700/80 transition-colors hover:bg-sky-500"
          style={{ height: `${Math.max(4, (d.tokens / max) * 100)}%` }}
        />
      ))}
    </div>
  );
}

// 团队视图的两列小表
function MiniTable({
  title,
  rows,
}: {
  title: string;
  rows: { name: string; primary: string; secondary: string }[];
}) {
  return (
    <div className="min-w-0 flex-1 rounded-lg border border-zinc-800 bg-zinc-900/50 px-4 py-3">
      <p className="text-xs font-medium text-zinc-400">{title}</p>
      {rows.length === 0 ? (
        <p className="mt-2 text-xs text-zinc-600">暂无数据</p>
      ) : (
        <ul className="mt-2 space-y-1.5">
          {rows.map((r) => (
            <li key={r.name} className="flex items-baseline justify-between gap-2 text-xs">
              <span className="min-w-0 truncate text-zinc-200">{r.name}</span>
              <span className="shrink-0 text-zinc-500">
                {r.primary} · {r.secondary}
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

export default function StatsCards({
  folder,
  scopeState,
  loggedIn = true,
}: {
  folder: string | null;
  scopeState?: SessionScopeState;
  loggedIn?: boolean;
}) {
  const [days, setDays] = useState<7 | 30>(7);
  const [view, setView] = useState<ViewKind>("mine");
  const scopeKey = scopeState ? sessionScopeQueryKey(scopeState, loggedIn) : "all";

  const q = useQuery({
    queryKey: ["/api/stats/overview", days, folder, scopeKey],
    queryFn: () => {
      const qs = new URLSearchParams({ days: String(days) });
      if (folder !== null) qs.set("folder", folder);
      if (scopeState) appendSessionScopeQuery(qs, scopeState, loggedIn);
      return api<StatsOverview>(`/api/stats/overview?${qs.toString()}`);
    },
    retry: (count, err) =>
      !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2,
  });

  if (q.isLoading) {
    return (
      <div className="mb-4 rounded-xl border border-zinc-800 bg-zinc-900/30 px-4 py-5">
        <p className="text-sm text-zinc-500">统计加载中…</p>
      </div>
    );
  }
  if (q.error || !q.data) {
    return null; // 统计失败不打扰列表页主功能
  }

  const { mine, team } = q.data;
  const isTeam = view === "team" && team != null;
  const topModel = mine.topModels[0]?.model;

  return (
    <div className="mb-4 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <div className="mb-3 flex flex-wrap items-center gap-2">
        {team && (
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {(
              [
                ["mine", "个人"],
                ["team", "团队"],
              ] as [ViewKind, string][]
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                onClick={() => setView(k)}
                className={`px-2.5 py-1 text-xs transition-colors ${
                  view === k
                    ? "bg-zinc-700 text-zinc-100"
                    : "bg-zinc-900 text-zinc-400 hover:text-zinc-200"
                }`}
              >
                {label}
              </button>
            ))}
          </div>
        )}
        <div className="ml-auto flex overflow-hidden rounded-md border border-zinc-700">
          {([7, 30] as const).map((d) => (
            <button
              key={d}
              type="button"
              onClick={() => setDays(d)}
              className={`px-2.5 py-1 text-xs transition-colors ${
                days === d
                  ? "bg-zinc-700 text-zinc-100"
                  : "bg-zinc-900 text-zinc-400 hover:text-zinc-200"
              }`}
            >
              {d} 天
            </button>
          ))}
        </div>
      </div>

      <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
        {isTeam && team ? (
          <>
            <Card label="会话（团队）" value={String(team.sessions)} />
            <Card label="Tokens" value={formatTokens(team.totalTokens)} />
            <Card label="费用" value={formatCost(team.costUsd)} />
            <Card label="活跃成员" value={String(team.activeUsers)} />
          </>
        ) : (
          <>
            <Card label="会话" value={String(mine.sessions)} />
            <Card label="Tokens" value={formatTokens(mine.totalTokens)} />
            <Card label="费用" value={formatCost(mine.costUsd)} />
            <Card label="Top 模型" value={topModel ?? "—"} sub={topModel ? `${mine.topModels[0].sessions} 会话` : undefined} />
          </>
        )}
      </div>

      <div className="mt-4">
        <p className="mb-1.5 text-xs text-zinc-500">每日 tokens（近 {days} 天）</p>
        <DailyBars daily={mine.daily} />
      </div>

      {isTeam && team && (
        <div className="mt-4 flex flex-col gap-2 sm:flex-row">
          <MiniTable
            title="Top 仓库"
            rows={team.topRepos.map((r) => ({
              name: r.repo,
              primary: `${r.sessions} 会话`,
              secondary: `${formatTokens(r.tokens)} tok`,
            }))}
          />
          <MiniTable
            title="Top 成员"
            rows={team.topMembers.map((m) => ({
              name: m.username,
              primary: `${m.sessions} 会话`,
              secondary: `${formatTokens(m.tokens)} tok`,
            }))}
          />
        </div>
      )}
    </div>
  );
}
