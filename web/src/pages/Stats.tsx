// /stats 统计页（AI 使用观察，设计 2026-12-10 usage-stats）：按范围（我的 / 全站 / 某个项目）和
// 时间窗口（近 7 / 30 / 90 天）看成员的 AI 使用、任务交付与返工线索，每个数字都能下钻。管理范围
// 还可以按人筛选：整页只看一个成员。范围、项目、天数、成员写在网址里，可以收藏。
// 数据源：GET /api/stats/usage 及其下的 sessions / tasks。

import { useCallback, useMemo, useState, type ReactNode } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { Link, useSearchParams } from "react-router-dom";
import {
  api,
  ApiError,
  fetchMeOptional,
  isLoginRequiredError,
  isServerNotConfiguredError,
} from "../api";
import { inShell } from "../shell";
import LoginPrompt from "../components/LoginPrompt";
import { useLoginModal } from "../components/LoginModal";
import type { DepartmentsResponse, ProjectSummary, UsageOverview } from "../types";
import { formatDeptSelectLabel } from "../lib/departments";
import {
  USAGE_DAYS,
  drillKey,
  memberName,
  parseUsageParams,
  sortMembers,
  sortMembersByName,
  usageQuery,
  type DrillTarget,
  type MemberSortKey,
  type UsageParams,
} from "../lib/usage";
import TopNav from "../components/TopNav";
import Drilldown from "../components/usage/Drilldown";
import MemberTable, { MemberCards } from "../components/usage/MemberTable";
import TaskPanel from "../components/usage/TaskPanel";
import { describeUsageError } from "../components/usage/UsageList";
import { Histogram, TopLists, TrendChart } from "../components/usage/UsageCharts";
import { segBtn } from "../components/usage/ui";

const selectCls =
  "rounded-md border border-zinc-700 bg-zinc-900 px-2 py-1 text-xs text-zinc-200 outline-none focus:border-zinc-500";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="mb-6 rounded-xl border border-zinc-800 bg-zinc-900/30 p-4">
      <h2 className="mb-3 text-base font-semibold tracking-tight">{title}</h2>
      {children}
    </section>
  );
}

export default function Stats() {
  const meQ = useQuery({ queryKey: ["me"], queryFn: fetchMeOptional, retry: false });
  const { openLoginModal } = useLoginModal();
  const [searchParams, setSearchParams] = useSearchParams();
  const rawSearch = searchParams.toString();
  const loggedIn = Boolean(meQ.data?.user);
  const deviceOnly = inShell && !loggedIn;
  const isAdmin = meQ.data?.user.role === "admin";
  // 网址已明确指定不依赖角色的范围（me 或带 project 的 project）时无需等待 /api/me 即可并发取数，
  // 打破 /api/me → /api/stats/usage 的串行瀑布流。桌面壳内仅对 me 提前放行，避免未登录发 project 401。
  const explicitScopeReady = useMemo(() => {
    const q = new URLSearchParams(rawSearch);
    const sc = q.get("scope");
    if (sc === "me") return true;
    if (!inShell && sc === "department" && !!q.get("department")) return true;
    return !inShell && sc === "project" && !!q.get("project");
  }, [rawSearch]);
  // 范围缺省随角色：站点管理员进「全站」，其他人进「我的」；桌面壳未登录锁定 scope = "me"。
  const params = useMemo(() => {
    const parsed = parseUsageParams(rawSearch, isAdmin);
    if (deviceOnly) {
      return { scope: "me" as const, days: parsed.days };
    }
    return parsed;
  }, [rawSearch, isAdmin, deviceOnly]);
  const [sortKey, setSortKey] = useState<MemberSortKey>("activeDays");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  const [picked, setPicked] = useState<DrillTarget | null>(null);

  // 范围下拉的候选：仅在已登录时拉取项目与部门列表，未登录设备态跳过。
  const projectsQ = useQuery({
    queryKey: ["projects"],
    queryFn: ({ signal }) => api<{ projects: ProjectSummary[] }>("/api/projects", { signal }),
    enabled: loggedIn,
    retry: false,
  });
  const deptsQ = useQuery({
    queryKey: ["departments"],
    queryFn: ({ signal }) => api<DepartmentsResponse>("/api/departments", { signal }),
    enabled: loggedIn,
    retry: false,
  });
  const manageable = useMemo(
    () => (projectsQ.data?.projects ?? []).filter((p) => isAdmin || p.role === "admin"),
    [projectsQ.data, isAdmin],
  );
  const manageableDepts = useMemo(() => {
    const all = deptsQ.data?.departments ?? [];
    if (isAdmin) return all;
    const managedSet = new Set(deptsQ.data?.managedDepartmentIds ?? []);
    return all.filter((d) => managedSet.has(d.id));
  }, [deptsQ.data, isAdmin]);
  const showScope = loggedIn && (isAdmin || manageable.length > 0 || manageableDepts.length > 0);
  const isMe = params.scope === "me";
  // 按人筛选：管理范围里只看一个成员。只看一个人时（「我的」或按人筛选），趋势的活跃数是活跃天数。
  const filtering = !isMe && !!params.user;
  const onePerson = isMe || filtering;

  // 改范围、天数或成员：写进网址，并收起已展开的明细（它属于上一个范围）。
  const go = useCallback(
    (next: UsageParams) => {
      setPicked(null);
      setSearchParams(usageQuery(next), { replace: true });
    },
    [setSearchParams],
  );

  const query = usageQuery(params);
  // 下钻明细点的是哪一行就带谁的 user，底下的查询串不能再带筛选的那个人。
  const base = usageQuery({
    scope: params.scope,
    project: params.project,
    department: params.department,
    days: params.days,
  });
  const q = useQuery({
    queryKey: ["usage", query],
    queryFn: ({ signal }) => api<UsageOverview>(`/api/stats/usage?${query}`, { signal }),
    enabled: meQ.isSuccess || explicitScopeReady,
    retry: (count, err) =>
      !isLoginRequiredError(err) && !isServerNotConfiguredError(err) && count < 2,
    // 切换 7/30/90 天或成员筛选时保留上一份数据，避免整棵 DOM 树瞬间卸载闪白与 TaskPanel 状态丢失。
    placeholderData: keepPreviousData,
  });
  const data = q.data;
  // 成员表是范围内的花名册，按人筛选时也不变（每行本来就是一个人的数字）。
  const roster = useMemo(() => data?.team?.rows ?? [], [data]);
  // 筛选的那个成员；网址里的 user 不在花名册里（已离开的成员、别的项目的人）时是 undefined。
  const member = filtering ? roster.find((r) => r.user.id === params.user) : undefined;
  const options = useMemo(() => sortMembersByName(roster), [roster]);
  const rows = useMemo(
    () => sortMembers(roster, sortKey, sortDir),
    [roster, sortKey, sortDir],
  );
  // 摆成数字卡的那一行：「我的」，或按人筛选时那个成员的。
  const solo = isMe ? data?.me : member;
  const trendTitle = data
    ? isMe
      ? `近 ${data.days} 天活跃 ${data.me?.activeDays ?? 0} 天`
      : member
        ? `近 ${data.days} 天 ${memberName(member)} 活跃 ${member.activeDays} 天`
        : `近 ${data.days} 天活跃成员 ${data.team?.active ?? 0} 人，共 ${data.team?.total ?? 0} 人`
    : "";

  const onSort = useCallback((key: MemberSortKey) => {
    setSortKey((prev) => {
      if (prev === key) {
        setSortDir((d) => (d === "desc" ? "asc" : "desc"));
        return prev;
      }
      setSortDir("desc");
      return key;
    });
  }, []);

  const closeDrilldown = useCallback(() => setPicked(null), []);

  // 范围被拒绝（不是管理员 / 项目看不到）：给一条回到「我的」的路，而不是让人重试。
  const denied =
    q.error instanceof ApiError &&
    (q.error.status === 403 || q.error.status === 404) &&
    q.error.code !== "endpoint_missing";
  const selectValue =
    params.scope === "project"
      ? `project:${params.project}`
      : params.scope === "department"
        ? `department:${params.department}`
        : params.scope;
  // 网址里的项目/部门不在候选里时补一个占位选项，下拉才显示得出当前值。
  const projectMissing =
    params.scope === "project" && !manageable.some((p) => p.id === params.project);
  const deptMissing =
    params.scope === "department" && !manageableDepts.some((d) => d.id === params.department);

  const drilldown = picked && (
    <Drilldown
      key={drillKey(picked)}
      query={base}
      target={picked}
      showProject={params.scope === "team" || params.scope === "department"}
      onClose={closeDrilldown}
    />
  );

  return (
    <div className="mx-auto max-w-6xl px-4 py-6">
      <TopNav />

      <div className="mb-4 flex flex-wrap items-end justify-between gap-3">
        <h1 className="text-xl font-semibold tracking-tight">统计</h1>
        <div className="flex flex-wrap items-center gap-2">
          {showScope && (
            <select
              value={selectValue}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "me" || v === "team") {
                  go({ scope: v, days: params.days });
                } else if (v.startsWith("department:")) {
                  go({
                    scope: "department",
                    department: v.slice("department:".length),
                    days: params.days,
                  });
                } else {
                  go({ scope: "project", project: v.slice("project:".length), days: params.days });
                }
              }}
              aria-label="范围"
              className={selectCls}
            >
              <option value="me">我的</option>
              {isAdmin && <option value="team">全站</option>}
              {manageableDepts.length > 0 && (
                <optgroup label="组织部门（含子部门）">
                  {manageableDepts.map((d) => (
                    <option key={d.id} value={`department:${d.id}`}>
                      {formatDeptSelectLabel(d)}
                    </option>
                  ))}
                </optgroup>
              )}
              {deptMissing && <option value={selectValue}>指定部门</option>}
              {manageable.length > 0 && (
                <optgroup label="协作项目">
                  {manageable.map((p) => (
                    <option key={p.id} value={`project:${p.id}`}>
                      项目：{p.name}
                    </option>
                  ))}
                </optgroup>
              )}
              {projectMissing && <option value={selectValue}>项目</option>}
            </select>
          )}
          {/* 按人筛选：整页只看这个成员。名单取自成员表，数据到了才有内容；换了范围，筛选随之清掉。 */}
          {!isMe && (
            <select
              value={params.user ?? ""}
              onChange={(e) => go({ ...params, user: e.target.value || undefined })}
              aria-label="成员"
              className={selectCls}
            >
              <option value="">全部成员</option>
              {options.map((r) => (
                <option key={r.user.id} value={r.user.id}>
                  {memberName(r)}
                </option>
              ))}
              {/* 成员表到了才能判断这个人在不在范围里；加载中不急着下结论。 */}
              {data && filtering && !member && (
                <option value={params.user}>不在范围里的成员</option>
              )}
            </select>
          )}
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            {USAGE_DAYS.map((d) => (
              <button
                key={d}
                type="button"
                onClick={() => go({ ...params, days: d })}
                className={segBtn(params.days === d)}
              >
                {d} 天
              </button>
            ))}
          </div>
        </div>
      </div>

      {!data && (meQ.isLoading || q.isLoading) && (
        <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>
      )}
      {q.error && isServerNotConfiguredError(q.error) && (
        <div className="mx-auto my-8 max-w-md rounded-xl border border-zinc-800 bg-zinc-900/60 p-8 text-center">
          <h2 className="text-base font-semibold text-zinc-100">尚未配置服务器地址</h2>
          <p className="mt-2 text-sm leading-6 text-zinc-400">
            配置服务器地址后即可开始采集并查看本机使用统计。
          </p>
          <div className="mt-5 flex flex-wrap items-center justify-center gap-2">
            {inShell && (
              <Link
                to="/local"
                className="rounded-md border border-zinc-700 px-4 py-2 text-sm text-zinc-200 transition-colors hover:border-zinc-500 hover:text-zinc-100"
              >
                去本机配置
              </Link>
            )}
            <button
              type="button"
              onClick={openLoginModal}
              className="rounded-md bg-zinc-100 px-4 py-2 text-sm font-medium text-zinc-900 transition-all hover:brightness-110"
            >
              直接登录
            </button>
          </div>
        </div>
      )}
      {q.error && isLoginRequiredError(q.error) && (
        <LoginPrompt
          title="登录后查看统计"
          description="当前统计视图需要登录账号后才能查看；登录后将自动绑定本机设备。"
        />
      )}
      {q.error && !isServerNotConfiguredError(q.error) && !isLoginRequiredError(q.error) && (
        <div className="rounded-xl border border-red-900 bg-red-950/50 p-6 text-center">
          <p className="text-sm text-red-300">
            {denied ? "没有权限查看这个范围" : describeUsageError(q.error, "统计")}
          </p>
          <button
            type="button"
            onClick={() => {
              if (denied) {
                go({ scope: "me", days: params.days });
              } else {
                void q.refetch();
              }
            }}
            className="mt-3 rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
          >
            {denied ? "回到我的" : "重试"}
          </button>
        </div>
      )}

      {data && (
        <>
          <Section title={trendTitle}>
            <TrendChart trend={data.trend} onePerson={onePerson} />
          </Section>

          {/* 项目范围的那句说明（会话只算关联目录的）在成员表自己脚下，不在这里重复。 */}
          <Section title={isMe ? "我的数字" : member ? `${memberName(member)}的数字` : "成员"}>
            {solo && (
              <>
                <MemberCards row={solo} onPick={setPicked} picked={picked} />
                {params.scope === "project" && solo.foldersLinked === 0 && (
                  <p className="mt-2 text-xs text-zinc-600">
                    {memberName(solo)}还没有把目录关联到项目，会话不会出现在项目统计里。
                  </p>
                )}
                {drilldown}
              </>
            )}
            {!onePerson && (
              <>
                <MemberTable
                  rows={rows}
                  projectScope={params.scope === "project"}
                  sortKey={sortKey}
                  sortDir={sortDir}
                  onSort={onSort}
                  onPick={setPicked}
                  picked={picked}
                />
                {drilldown}
              </>
            )}
            {filtering && !member && (
              <p className="text-xs text-zinc-600">
                这位成员不在这个范围里，看不到对应的数字。
                <button
                  type="button"
                  onClick={() => go({ ...params, user: undefined })}
                  className="ml-2 underline hover:text-zinc-300"
                >
                  看全部成员
                </button>
              </p>
            )}
          </Section>

          <TaskPanel
            query={query}
            summary={data.tasks}
            showProject={params.scope === "team"}
            who={member && memberName(member)}
          />
          <p className="-mt-4 mb-6 text-xs text-zinc-600">
            成员表各行相加可能不等于任务汇总：汇总里还有没指定处理人的任务和已离开项目的成员做的任务。
            按期按现在的截止时间算。
          </p>

          <Section title={member ? `用法（${memberName(member)}）` : "用法"}>
            <div className="grid gap-6 lg:grid-cols-2">
              <Histogram
                title="会话长度分布"
                buckets={data.lengths}
                hint="窗口内开始的会话按消息数分档"
              />
              <Histogram
                title="工具调用/提问分布"
                buckets={data.toolsPerPrompt}
                hint="按单条会话的「工具调用 ÷ 提问数」分档；没有提问的会话不参与"
              />
            </div>
            <div className="mt-6">
              <TopLists
                compactions={data.topCompactions}
                deletions={data.topDeletions}
                showUser={!onePerson}
              />
            </div>
          </Section>
        </>
      )}
    </div>
  );
}
