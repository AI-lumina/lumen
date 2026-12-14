// ACL 权限矩阵 tab：行=用户、列=仓库，勾选 = 该用户可见该仓库。
// 服务端形态见 internal/api/admin_handlers.go handleAdminGetACL/PutACL：
//   GET  {users:[{id,username,role}], repos:[{id,repo,lastActivity}], grants:[[uid,rid],...]}
//   PUT  {grants:[[uid,rid],...]} 全量替换（校验失败 400 unknown_ref，不改矩阵）。
// 编辑态是本地 Set<"uid|rid">；脏检查（≠服务端 grants）→ 底部粘性条 保存/放弃。

import { useEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "../api";
import type { AclMatrix as AclMatrixData } from "../types";

// 用户/仓库 id 都是 128-bit hex，不含 "|"；"uid|rid" 作为编辑态的 cell 键。
const pairKey = (uid: string, rid: string) => `${uid}|${rid}`;

function sameSet(a: Set<string>, b: Set<string>): boolean {
  if (a.size !== b.size) return false;
  for (const v of a) {
    if (!b.has(v)) return false;
  }
  return true;
}

function describeSaveError(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return err instanceof Error ? err.message : "保存失败";
  }
  switch (err.code) {
    case "unknown_ref":
      return "矩阵包含无效的用户或仓库引用";
    case "bad_request":
      return "请求格式无效";
    default:
      return `保存失败（${err.code}）`;
  }
}

export default function AclMatrix() {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["admin-acl"],
    queryFn: () => api<AclMatrixData>("/api/admin/acl"),
  });

  // initial = 服务端最新 grants；selected = 本地编辑态。
  // grantsKey 用于检测服务端数据真正变化（首次加载/保存后重取/他人改动），
  // 内容一致时不重置（避免窗口聚焦自动重取打断未保存的编辑）。
  const [initial, setInitial] = useState<Set<string>>(new Set());
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [notice, setNotice] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);

  const grantsKey = useMemo(() => {
    const g = q.data?.grants ?? [];
    return g.map(([u, r]) => pairKey(u, r)).sort().join("\n");
  }, [q.data]);

  useEffect(() => {
    const next = grantsKey ? new Set(grantsKey.split("\n")) : new Set<string>();
    setInitial((prev) => (sameSet(prev, next) ? prev : next));
    setSelected((prev) => (sameSet(prev, next) ? prev : next));
  }, [grantsKey]);

  const dirty = !sameSet(initial, selected);

  const users = q.data?.users ?? [];
  const repos = q.data?.repos ?? [];

  // 从未被任何 grant 覆盖的仓库（以服务端 initial 为准）→ 列头黄点
  const grantedRepoIds = useMemo(() => {
    const s = new Set<string>();
    for (const k of initial) s.add(k.split("|")[1]);
    return s;
  }, [initial]);

  function toggle(uid: string, rid: string) {
    setNotice(null);
    setSelected((prev) => {
      const n = new Set(prev);
      const k = pairKey(uid, rid);
      if (n.has(k)) n.delete(k);
      else n.add(k);
      return n;
    });
  }

  function toggleRow(uid: string) {
    setNotice(null);
    setSelected((prev) => {
      const n = new Set(prev);
      const allOn = repos.every((r) => n.has(pairKey(uid, r.id)));
      for (const r of repos) {
        if (allOn) n.delete(pairKey(uid, r.id));
        else n.add(pairKey(uid, r.id));
      }
      return n;
    });
  }

  function toggleCol(rid: string) {
    setNotice(null);
    setSelected((prev) => {
      const n = new Set(prev);
      const allOn = users.every((u) => n.has(pairKey(u.id, rid)));
      for (const u of users) {
        if (allOn) n.delete(pairKey(u.id, rid));
        else n.add(pairKey(u.id, rid));
      }
      return n;
    });
  }

  function discard() {
    setSelected(new Set(initial));
    setSaveError(null);
    setNotice(null);
  }

  const saveMut = useMutation({
    mutationFn: () =>
      api("/api/admin/acl", {
        method: "PUT",
        body: JSON.stringify({
          grants: [...selected].map((k) => k.split("|")),
        }),
      }),
    onSuccess: () => {
      setSaveError(null);
      setNotice("权限已保存");
      qc.invalidateQueries({ queryKey: ["admin-acl"] });
    },
    onError: (err) => {
      setNotice(null);
      setSaveError(describeSaveError(err));
    },
  });

  if (q.isLoading) {
    return <p className="py-16 text-center text-sm text-zinc-500">加载中…</p>;
  }
  if (q.error) {
    return (
      <p className="py-16 text-center text-sm text-red-400">
        加载失败：{q.error instanceof Error ? q.error.message : "未知错误"}
      </p>
    );
  }
  if (repos.length === 0) {
    return (
      <div className="rounded-xl border border-dashed border-zinc-800 py-16 text-center">
        <p className="text-sm text-zinc-400">还没有仓库可分配</p>
        <p className="mt-1 text-xs text-zinc-600">
          团队仓库的会话首次采集后会自动出现在这里
        </p>
      </div>
    );
  }

  return (
    <div>
      {notice && !dirty && (
        <p className="mb-3 rounded-md border border-emerald-900 bg-emerald-950/50 px-3 py-2 text-sm text-emerald-300">
          {notice}
        </p>
      )}

      <div className="overflow-x-auto rounded-xl border border-zinc-800 bg-zinc-900/50">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-zinc-800">
              <th className="min-w-[10rem] px-4 py-3 text-xs font-medium text-zinc-500">
                {users.length} 用户 × {repos.length} 仓库
                <span className="ml-2 font-normal text-zinc-600">
                  · {initial.size} 项授权
                </span>
              </th>
              {repos.map((r) => {
                const allOn = users.every((u) => selected.has(pairKey(u.id, r.id)));
                const someOn = users.some((u) => selected.has(pairKey(u.id, r.id)));
                return (
                  <th key={r.id} className="px-3 py-3 text-center align-bottom">
                    <div className="flex flex-col items-center gap-1.5">
                      <TriStateCheckbox
                        checked={allOn}
                        indeterminate={someOn && !allOn}
                        onChange={() => toggleCol(r.id)}
                        ariaLabel={`全选仓库：${r.repo}`}
                      />
                      <span className="flex max-w-[9rem] items-center gap-1 text-xs font-normal text-zinc-400">
                        <span className="truncate" title={r.repo}>
                          {r.repo}
                        </span>
                        {!grantedRepoIds.has(r.id) && (
                          <span
                            className="h-1.5 w-1.5 shrink-0 rounded-full bg-amber-400"
                            title="尚未分配给任何人"
                          />
                        )}
                      </span>
                    </div>
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {users.map((u) => {
              const rowAll = repos.every((r) => selected.has(pairKey(u.id, r.id)));
              const rowSome = repos.some((r) => selected.has(pairKey(u.id, r.id)));
              return (
                <tr key={u.id} className="border-b border-zinc-800 last:border-b-0">
                  <th className="px-4 py-2.5 text-left text-sm font-medium text-zinc-300">
                    <div className="flex items-center gap-2">
                      <TriStateCheckbox
                        checked={rowAll}
                        indeterminate={rowSome && !rowAll}
                        onChange={() => toggleRow(u.id)}
                        ariaLabel={`全选用户：${u.username}`}
                      />
                      <span
                        className="max-w-[9rem] truncate"
                        title={`${u.username}（${u.role === "admin" ? "管理员" : "成员"}）`}
                      >
                        {u.username}
                      </span>
                    </div>
                  </th>
                  {repos.map((r) => {
                    const k = pairKey(u.id, r.id);
                    return (
                      <td key={r.id} className="px-3 py-2 text-center">
                        <input
                          type="checkbox"
                          checked={selected.has(k)}
                          onChange={() => toggle(u.id, r.id)}
                          className="h-4 w-4 cursor-pointer accent-zinc-100"
                          aria-label={`${u.username} 可见 ${r.repo}`}
                        />
                      </td>
                    );
                  })}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>

      {dirty && (
        <div className="sticky bottom-0 -mx-4 mt-4 border-t border-zinc-700 bg-zinc-900/95 px-4 py-3 backdrop-blur">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <span className="text-sm text-amber-300">有未保存的更改</span>
            <div className="flex items-center gap-3">
              {saveError && <span className="text-xs text-red-400">{saveError}</span>}
              <button
                onClick={discard}
                disabled={saveMut.isPending}
                className="rounded-md border border-zinc-700 px-3 py-1.5 text-sm text-zinc-400 hover:text-zinc-200 disabled:opacity-50"
              >
                放弃
              </button>
              <button
                onClick={() => saveMut.mutate()}
                disabled={saveMut.isPending}
                className="rounded-md bg-zinc-100 px-3 py-1.5 text-sm font-medium text-zinc-900 hover:brightness-110 disabled:opacity-50"
              >
                {saveMut.isPending ? "保存中…" : "保存"}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

// 原生 checkbox + ref 驱动的 indeterminate 半选态（HTML 属性无法直接声明）。
function TriStateCheckbox({
  checked,
  indeterminate,
  onChange,
  ariaLabel,
}: {
  checked: boolean;
  indeterminate: boolean;
  onChange: () => void;
  ariaLabel: string;
}) {
  const ref = useRef<HTMLInputElement | null>(null);
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate;
  });
  return (
    <input
      ref={ref}
      type="checkbox"
      checked={checked}
      onChange={onChange}
      aria-label={ariaLabel}
      className="h-4 w-4 cursor-pointer accent-zinc-100"
    />
  );
}
