import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, apiPost, ApiError } from "../api";
import type { CollaboratorRole, Project, TaskCollaborator } from "../types";
import { Avatar } from "./Pill";

const ROLE_LABEL: Record<CollaboratorRole, string> = {
  participant: "共同推进",
  watcher: "关注",
};

function errText(err: unknown): string {
  if (!(err instanceof ApiError)) return err instanceof Error ? err.message : "操作失败";
  if (err.code === "read_only") return "项目已归档，不能修改任务参与人";
  return err.describe();
}

export default function TaskCollaborators({
  taskId,
  project,
  readOnly,
  onChanged,
}: {
  taskId: string;
  project: Project;
  readOnly: boolean;
  onChanged?: () => void;
}) {
  const qc = useQueryClient();
  const q = useQuery({
    queryKey: ["task-collaborators", taskId],
    queryFn: () => api<{ collaborators: TaskCollaborator[] }>(`/api/tasks/${taskId}/collaborators`),
  });
  const [pick, setPick] = useState("");
  const [role, setRole] = useState<CollaboratorRole>("participant");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const collaborators = q.data?.collaborators ?? [];
  const candidate = useMemo(
    () => project.members.filter((m) => !collaborators.some((c) => c.user.id === m.id)),
    [project.members, collaborators],
  );

  async function run(fn: () => Promise<unknown>) {
    setBusy(true);
    setError(null);
    try {
      await fn();
      await qc.invalidateQueries({ queryKey: ["task-collaborators", taskId] });
      onChanged?.();
    } catch (err) {
      setError(errText(err));
    } finally {
      setBusy(false);
    }
  }

  async function add() {
    if (!pick) return;
    await run(() => apiPost(`/api/tasks/${taskId}/collaborators`, { userId: pick, role }));
    setPick("");
  }

  return (
    <section className="rounded-xl border border-zinc-800 bg-zinc-900/50 p-4">
      <div className="flex flex-wrap items-center gap-2">
        <div>
          <h3 className="text-sm font-semibold text-zinc-200">任务参与人</h3>
          <p className="mt-0.5 text-xs text-zinc-500">
            任务对全部项目成员可见；这里标记共同推进或关注这项工作的成员。
          </p>
        </div>
        <span className="ml-auto text-xs text-zinc-600">{collaborators.length} 人</span>
      </div>
      {error && (
        <p className="mt-2 rounded border border-red-900 bg-red-950/40 px-2 py-1.5 text-xs text-red-300">
          {error}
        </p>
      )}
      <div className="mt-3 space-y-1.5">
        {collaborators.map((item) => (
          <div key={item.user.id} className="flex items-center gap-2 rounded-md bg-zinc-950/60 px-2 py-1.5">
            <Avatar username={item.user.username} size="sm" />
            <span className="min-w-0 flex-1 truncate text-xs text-zinc-300">
              {item.user.displayName || item.user.username}
            </span>
            <span className="rounded border border-zinc-800 px-1.5 py-0.5 text-[10px] text-zinc-500">
              {ROLE_LABEL[item.role]}
            </span>
            <button
              className="text-[10px] text-zinc-600 hover:text-red-300 disabled:opacity-30"
              disabled={readOnly || busy}
              onClick={() =>
                void run(() =>
                  api(`/api/tasks/${taskId}/collaborators/${item.user.id}`, { method: "DELETE" }),
                )
              }
            >
              移除
            </button>
          </div>
        ))}
        {!q.isLoading && collaborators.length === 0 && (
          <p className="py-2 text-xs text-zinc-600">还没有显式参与人。</p>
        )}
      </div>
      <div className="mt-3 flex flex-wrap gap-1.5">
        <select
          value={pick}
          onChange={(e) => setPick(e.target.value)}
          disabled={readOnly || busy || candidate.length === 0}
          className="min-w-32 flex-1 rounded border border-zinc-800 bg-zinc-950 px-2 py-1 text-xs text-zinc-300"
        >
          <option value="">选择项目成员</option>
          {candidate.map((m) => (
            <option key={m.id} value={m.id}>
              {m.displayName || m.username}
            </option>
          ))}
        </select>
        <select
          value={role}
          onChange={(e) => setRole(e.target.value as CollaboratorRole)}
          disabled={readOnly || busy}
          className="rounded border border-zinc-800 bg-zinc-950 px-2 py-1 text-xs text-zinc-300"
        >
          <option value="participant">共同推进</option>
          <option value="watcher">关注</option>
        </select>
        <button
          onClick={() => void add()}
          disabled={readOnly || busy || !pick}
          className="rounded-md border border-zinc-700 px-2.5 py-1 text-xs text-zinc-300 hover:border-zinc-500 disabled:opacity-40"
        >
          + 添加
        </button>
      </div>
    </section>
  );
}
