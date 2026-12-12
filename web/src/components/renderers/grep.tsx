// Grep 工具渲染：pattern 头部 + 结果 pre（非字符串结果退回 pretty JSON）。

import { memo } from "react";
import type { Message } from "../../types";
import { clampOutput, MAX_RENDER_CHARS } from "../../lib/format";
import { JsonView } from "./json";

function inputObj(m: Message): Record<string, unknown> {
  return m.input && typeof m.input === "object"
    ? (m.input as Record<string, unknown>)
    : {};
}

// memo：m 来自会话数据（引用稳定），父级因轮询/状态重渲染时不重新截断输出。
export const GrepView = memo(function GrepView({ m }: { m: Message }) {
  const inp = inputObj(m);
  const pattern = typeof inp.pattern === "string" ? inp.pattern : "";
  const path = typeof inp.path === "string" ? inp.path : "";
  const raw =
    typeof m.output === "string"
      ? (m.output as string).replace(/\n$/, "")
      : null;
  const clamped = raw !== null ? clampOutput(raw) : null;

  return (
    <div className="mt-1 space-y-1">
      <div className="flex flex-wrap items-center gap-2 text-xs text-zinc-400">
        <code className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-amber-300">
          /{pattern}/
        </code>
        {path && <span className="truncate font-mono text-zinc-500">{path}</span>}
      </div>
      {clamped?.truncated && (
        <p className="text-xs text-yellow-600">
          输出已截断（超过 {MAX_RENDER_CHARS.toLocaleString()} 字符）
        </p>
      )}
      {clamped !== null ? (
        <pre className="max-h-64 overflow-auto rounded-md border border-zinc-800 bg-zinc-950 px-2 py-1.5 font-mono text-xs whitespace-pre-wrap break-all text-zinc-300">
          {clamped.text}
        </pre>
      ) : m.output != null ? (
        <JsonView m={m} />
      ) : null}
    </div>
  );
});
