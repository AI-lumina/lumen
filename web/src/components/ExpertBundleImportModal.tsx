// 压缩包导入弹窗：支持上传 .tar.gz 专家包。
// - 桌面客户端（inShell）：支持一步导入到本机隔离目录（含专家专属 skills，不混入全局 skills），
//   并可选同步提交发布到团队（管理员审核后全员可用）；
// - 纯浏览器网页：直接上传到服务端创建专家（草稿或提交管理员审核）。

import { useState, type ChangeEvent, type FormEvent } from "react";
import type { CatalogExpert, LocalInstalledExpert } from "../types";
import { inShell } from "../shell";
import { ApiError } from "../api";

const btnCls =
  "rounded-lg border border-zinc-700 px-3 py-1.5 text-xs text-zinc-300 transition-colors hover:border-zinc-500 hover:text-zinc-100 disabled:cursor-not-allowed disabled:opacity-40";
const primaryBtn =
  "rounded-lg bg-zinc-100 px-3.5 py-1.5 text-xs font-medium text-zinc-900 transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-40";

async function uploadMultipart<T>(url: string, formData: FormData): Promise<T> {
  const res = await fetch(url, {
    method: "POST",
    credentials: "include",
    body: formData,
  });
  const text = await res.text();
  let parsed: unknown = null;
  try {
    parsed = text ? JSON.parse(text) : null;
  } catch {
    parsed = null;
  }
  if (!res.ok) {
    const obj = (parsed && typeof parsed === "object" ? parsed : {}) as Record<string, unknown>;
    const code = typeof obj.error === "string" ? obj.error : `http_${res.status}`;
    const msg =
      typeof obj.message === "string"
        ? obj.message
        : typeof obj.detail === "string"
          ? obj.detail
          : Array.isArray(obj.detail)
            ? (obj.detail as { field: string; reason: string }[])
                .map((d) => `${d.field}: ${d.reason}`)
                .join("；")
            : "";
    throw new ApiError(res.status, code, obj.detail, msg || undefined);
  }
  return parsed as T;
}

export interface BundleImportResult {
  installed?: LocalInstalledExpert;
  published?: CatalogExpert;
  publishErr?: string;
}

export default function ExpertBundleImportModal({
  isSiteAdmin,
  onClose,
  onImported,
}: {
  isSiteAdmin: boolean;
  onClose: () => void;
  onImported: (result: BundleImportResult) => void;
}) {
  const [file, setFile] = useState<File | null>(null);
  const [installLocal, setInstallLocal] = useState<boolean>(inShell);
  const [publishMode, setPublishMode] = useState<"none" | "draft" | "submit">(
    inShell ? "submit" : "submit",
  );
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  function onFileChange(e: ChangeEvent<HTMLInputElement>) {
    const picked = e.target.files?.[0] ?? null;
    setFile(picked);
    setErr(null);
  }

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (!file) {
      setErr("请先选择一个 .tar.gz 专家压缩包");
      return;
    }
    setBusy(true);
    setErr(null);
    try {
      if (inShell && installLocal) {
        const fd = new FormData();
        fd.append("file", file);
        if (publishMode !== "none") {
          fd.append("publish", publishMode);
        }
        const res = await uploadMultipart<BundleImportResult>("/api/local/experts/import", fd);
        onImported(res);
      } else {
        const fd = new FormData();
        fd.append("file", file);
        if (publishMode === "submit") {
          fd.append("submit", "1");
        }
        const created = await uploadMultipart<CatalogExpert>("/api/experts/upload-bundle", fd);
        onImported({ published: created });
      }
    } catch (e2) {
      if (e2 instanceof ApiError) {
        if (e2.code === "conflict") {
          setErr("该专家标识（slug）与已有已发布或内置专家冲突");
        } else {
          setErr(e2.humanMessage || e2.describe());
        }
      } else {
        setErr(e2 instanceof Error ? e2.message : "导入失败");
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose();
      }}
    >
      <form
        onSubmit={(e) => void onSubmit(e)}
        className="w-full max-w-lg overflow-hidden rounded-2xl border border-zinc-800 bg-zinc-950"
      >
        <div className="flex items-center border-b border-zinc-800 px-5 py-4">
          <div>
            <h3 className="text-base font-semibold text-zinc-100">导入专家压缩包 (.tar.gz)</h3>
            <p className="mt-0.5 text-xs text-zinc-500">
              自动解析角色设定、专家团成员、头像、快捷开场白与专属技能（专属技能严格隔离，不与本机全局技能混淆）。
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={busy}
            className="ml-auto text-zinc-500 hover:text-zinc-200"
          >
            ✕
          </button>
        </div>

        <div className="space-y-4 px-5 py-4">
          {err && (
            <p className="rounded-lg border border-red-900 bg-red-950/50 px-3 py-2 text-xs text-red-300">
              {err}
            </p>
          )}

          <label className="flex cursor-pointer flex-col items-center justify-center rounded-xl border border-dashed border-zinc-700 bg-zinc-900/50 px-4 py-8 text-center transition-colors hover:border-zinc-500">
            <span className="text-2xl">📦</span>
            <span className="mt-2 text-sm font-medium text-zinc-200">
              {file ? file.name : "点击选择 .tar.gz 专家压缩包"}
            </span>
            <span className="mt-1 text-xs text-zinc-500">
              {file
                ? `${(file.size / 1024).toFixed(1)} KB`
                : "支持标准专家包（含 .codebuddy-plugin/plugin.json、agents/*.md、skills/*、avatars/*），上限 64 MB"}
            </span>
            <input
              type="file"
              accept=".tar.gz,.tgz,application/gzip,application/x-gzip"
              onChange={onFileChange}
              className="hidden"
            />
          </label>

          {inShell && (
            <div className="space-y-2 rounded-xl border border-zinc-800 bg-zinc-900/40 p-3 text-xs">
              <label className="flex items-center gap-2 text-zinc-200">
                <input
                  type="checkbox"
                  checked={installLocal}
                  onChange={(e) => setInstallLocal(e.target.checked)}
                />
                <span>
                  安装到本机独立专家目录（专家与专属技能仅归本专家使用，不写入全局 skills）
                </span>
              </label>
              <div className="flex flex-wrap items-center gap-3 pl-5 pt-1 text-zinc-400">
                <span>团队共享：</span>
                <label className="flex items-center gap-1">
                  <input
                    type="radio"
                    name="pub"
                    checked={publishMode === "submit"}
                    onChange={() => setPublishMode("submit")}
                  />
                  {isSiteAdmin ? "同时发布给全团队" : "同时提交管理员审核"}
                </label>
                <label className="flex items-center gap-1">
                  <input
                    type="radio"
                    name="pub"
                    checked={publishMode === "draft"}
                    onChange={() => setPublishMode("draft")}
                  />
                  存为服务端草稿
                </label>
                {installLocal && (
                  <label className="flex items-center gap-1">
                    <input
                      type="radio"
                      name="pub"
                      checked={publishMode === "none"}
                      onChange={() => setPublishMode("none")}
                    />
                    仅本机使用
                  </label>
                )}
              </div>
            </div>
          )}

          {!inShell && (
            <div className="flex flex-wrap items-center gap-4 rounded-xl border border-zinc-800 bg-zinc-900/40 p-3 text-xs text-zinc-300">
              <span className="text-zinc-500">上传后：</span>
              <label className="flex items-center gap-1.5">
                <input
                  type="radio"
                  name="webpub"
                  checked={publishMode === "submit"}
                  onChange={() => setPublishMode("submit")}
                />
                {isSiteAdmin ? "直接发布给全团队" : "提交管理员审核"}
              </label>
              <label className="flex items-center gap-1.5">
                <input
                  type="radio"
                  name="webpub"
                  checked={publishMode === "draft"}
                  onChange={() => setPublishMode("draft")}
                />
                仅保存为草稿
              </label>
            </div>
          )}
        </div>

        <div className="flex items-center justify-end gap-2 border-t border-zinc-800 px-5 py-3.5">
          <button type="button" className={btnCls} onClick={onClose} disabled={busy}>
            取消
          </button>
          <button type="submit" className={primaryBtn} disabled={busy || !file}>
            {busy ? "导入解析中…" : inShell && installLocal ? "导入并安装" : "上传导入"}
          </button>
        </div>
      </form>
    </div>
  );
}
