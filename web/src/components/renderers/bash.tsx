// Bash 渲染：命令 code block；输出 pre；剥离 ANSI 转义序列。
// output 形态：字符串、{stdout, stderr} 或其他 JSON。

import { memo } from "react";
import type { Message } from "../../types";
import { clampOutput, MAX_RENDER_CHARS } from "../../lib/format";
import { JsonView } from "./json";

const MAX_RENDER_CHARS_LABEL = MAX_RENDER_CHARS.toLocaleString();

// ANSI CSI/OSC/其他转义序列（覆盖常见的 \x1b[..m 等）
const ANSI_RE = /\x1B(?:[@-Z\\-_]|\[[0-?]*[ -/]*[@-~]|\][^\x07\x1B]*(?:\x07|\x1B\\))/g;

export function stripAnsi(s: string): string {
  return s.replace(ANSI_RE, "");
}

function inputObj(m: Message): Record<string, unknown> {
  return m.input && typeof m.input === "object"
    ? (m.input as Record<string, unknown>)
    : {};
}

// 先按 2 倍上限预切片再剥离 ANSI 转义序列，避免 MB 级构建日志全量跑正则后再丢弃。
function cleanOutput(s: string): { text: string; truncated: boolean } {
  const preLimit = MAX_RENDER_CHARS * 2;
  const preTruncated = s.length > preLimit;
  const slice = preTruncated ? s.slice(0, preLimit) : s;
  const stripped = slice.includes("\x1b") ? stripAnsi(slice) : slice;
  const clamped = clampOutput(stripped);
  return { text: clamped.text, truncated: clamped.truncated || preTruncated };
}

// memo：m 来自会话数据（引用稳定），父级因轮询/状态重渲染时不重跑 ANSI 剥离与截断。
export const BashView = memo(function BashView({ m }: { m: Message }) {
  const inp = inputObj(m);
  const command = typeof inp.command === "string" ? inp.command : "";
  const out = m.output;

  let stdout: string | null = null;
  let stderr: string | null = null;
  let stdoutTruncated = false;
  let stderrTruncated = false;
  let fallbackJson: unknown = null;
  if (typeof out === "string") {
    const c = cleanOutput(out);
    stdout = c.text;
    stdoutTruncated = c.truncated;
  } else if (out && typeof out === "object") {
    const o = out as Record<string, unknown>;
    if (typeof o.stdout === "string" || typeof o.stderr === "string") {
      if (typeof o.stdout === "string") {
        const c = cleanOutput(o.stdout);
        stdout = c.text;
        stdoutTruncated = c.truncated;
      }
      if (typeof o.stderr === "string") {
        const c = cleanOutput(o.stderr);
        stderr = c.text;
        stderrTruncated = c.truncated;
      }
    } else {
      fallbackJson = out;
    }
  } else if (out != null) {
    fallbackJson = out;
  }

  return (
    <div className="mt-1 space-y-1">
      {command && (
        <pre className="overflow-x-auto rounded-md border border-zinc-800 bg-zinc-950 px-2 py-1.5 font-mono text-xs text-amber-300">
          <span className="select-none text-zinc-600">$ </span>
          {command}
        </pre>
      )}
      {stdoutTruncated && (
        <p className="text-xs text-yellow-600">
          输出已截断（超过 {MAX_RENDER_CHARS_LABEL} 字符）
        </p>
      )}
      {stdout && (
        <pre className="max-h-64 overflow-auto rounded-md border border-zinc-800 bg-zinc-950 px-2 py-1.5 font-mono text-xs whitespace-pre-wrap break-all text-zinc-300">
          {stdout}
        </pre>
      )}
      {stderrTruncated && (
        <p className="text-xs text-yellow-600">
          错误输出已截断（超过 {MAX_RENDER_CHARS_LABEL} 字符）
        </p>
      )}
      {stderr && (
        <pre className="max-h-64 overflow-auto rounded-md border border-red-900/60 bg-red-950/40 px-2 py-1.5 font-mono text-xs whitespace-pre-wrap break-all text-red-300">
          {stderr}
        </pre>
      )}
      {fallbackJson !== null && <JsonView m={m} />}
      {command === "" && stdout === null && stderr === null && fallbackJson === null && (
        <p className="text-xs text-zinc-600">（无输出）</p>
      )}
    </div>
  );
});
