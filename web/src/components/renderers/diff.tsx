// Edit/Write 的 diff 渲染：逐行 +绿 / −红 / 上下文灰。
// Edit input 为后端改写后的 {file_path, diff[, lineOffset]}（claudecode/convert.go rewriteEditInput）；
// Write input 为 {file_path, content}，content 整体当作新增行渲染。
// M2 不引 @pierre/diffs 等重渲染库（计划约定，M4 打磨）。

import type { Message } from "../../types";

function inputObj(m: Message): Record<string, unknown> {
  return m.input && typeof m.input === "object"
    ? (m.input as Record<string, unknown>)
    : {};
}

function diffLinesOf(m: Message): string[] {
  const inp = inputObj(m);
  if (typeof inp.diff === "string" && inp.diff) {
    return trimTrailingNewline(inp.diff).split("\n");
  }
  if (typeof inp.content === "string" && inp.content) {
    // Write：全部按新增行渲染
    return trimTrailingNewline(inp.content)
      .split("\n")
      .map((l) => "+" + l);
  }
  return [];
}

function trimTrailingNewline(s: string): string {
  return s.endsWith("\n") ? s.slice(0, -1) : s;
}

function lineClass(l: string): string {
  if (l.startsWith("+")) return "bg-emerald-950/50 text-emerald-300";
  if (l.startsWith("-")) return "bg-red-950/50 text-red-300";
  return "text-zinc-400";
}

export function DiffView({ m }: { m: Message }) {
  const inp = inputObj(m);
  const filePath = typeof inp.file_path === "string" ? inp.file_path : "";
  const lines = diffLinesOf(m);
  const lineOffset = typeof inp.lineOffset === "number" ? inp.lineOffset : null;
  const added = lines.filter((l) => l.startsWith("+")).length;
  const removed = lines.filter((l) => l.startsWith("-")).length;

  return (
    <div className="mt-1 overflow-hidden rounded-md border border-zinc-800 bg-zinc-950">
      <div className="flex items-center justify-between border-b border-zinc-800 bg-zinc-900/60 px-2 py-1">
        <span className="truncate font-mono text-xs text-zinc-400">
          {filePath || "(无文件路径)"}
        </span>
        <span className="ml-2 shrink-0 font-mono text-[10px] text-zinc-500">
          <span className="text-emerald-400">+{added}</span>{" "}
          <span className="text-red-400">−{removed}</span>
        </span>
      </div>
      <div className="max-h-96 overflow-auto py-1">
        {lines.length === 0 && (
          <p className="px-2 py-1 text-xs text-zinc-600">（空 diff）</p>
        )}
        {lines.map((l, i) => (
          <div
            key={i}
            className={`whitespace-pre-wrap break-all px-2 font-mono text-xs leading-5 ${lineClass(l)}`}
          >
            {l || " "}
          </div>
        ))}
      </div>
      {lineOffset !== null && (
        <div className="border-t border-zinc-800 px-2 py-1 text-[10px] text-zinc-600">
          旧起始行 {lineOffset}
        </div>
      )}
    </div>
  );
}
