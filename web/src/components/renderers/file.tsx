// Read 工具渲染：<pre> 带行号（结构化输出 {file:{content}} 时），否则纯文本。
// Claude Code 的 Read 结构化结果常带 cat -n 风格 "   12\t" 前缀——检测到就剥掉前缀、
// 用行号槽重绘，避免双重编号；没有前缀则自增编号。

import { memo, useMemo } from "react";
import type { Message } from "../../types";
import { JsonView } from "./json";
import { ShowAllRowsButton, useBoundedRows } from "./bounded";

function inputObj(m: Message): Record<string, unknown> {
  return m.input && typeof m.input === "object"
    ? (m.input as Record<string, unknown>)
    : {};
}

interface FileContent {
  content: string;
  startLine: number; // 1 起始；无结构化编号时 0
}

// 从结构化 output 提取 {file:{content}}（兼容 Claude Code 的 numLines/startLine 形态）。
// startLine>1 的 Read：内容通常自带 cat -n 编号前缀（走下方编号剥离路径，天然正确）；
// 内容无前缀时回退用结构化 startLine 起编，避免从 1 误编。
function extractFileContent(m: Message): FileContent | null {
  if (!m.output || typeof m.output !== "object") return null;
  const o = m.output as Record<string, unknown>;
  if (!o.file || typeof o.file !== "object") return null;
  const f = o.file as Record<string, unknown>;
  if (typeof f.content !== "string") return null;
  return {
    content: f.content,
    startLine: typeof f.startLine === "number" && Number.isFinite(f.startLine) ? f.startLine : 0,
  };
}

const NUM_PREFIX_RE = /^(\s*\d+)\t/;

function renderLines(m: Message): { n: number; text: string }[] | null {
  const fc = extractFileContent(m);
  const raw = fc ? fc.content : typeof m.output === "string" ? m.output : null;
  if (raw === null) return null;

  const lines = raw.replace(/\n$/, "").split("\n");
  const numbered = lines.filter((l) => NUM_PREFIX_RE.test(l)).length;
  // 纯字符串输出同样适用：ZCode 的 Read 输出是带 "     1\t" 前缀的纯文本，不剥离会与
  // 行号槽形成双重编号。Claude Code 的纯文本输出用 "→" 分隔，不匹配 NUM_PREFIX_RE，行为不变。
  if (numbered >= Math.max(1, Math.floor(lines.length * 0.8))) {
    // 自带编号：剥掉前缀保留行号
    let first = 1;
    const out: { n: number; text: string }[] = [];
    for (const l of lines) {
      const mm = l.match(NUM_PREFIX_RE);
      if (mm) {
        first = parseInt(mm[1].trim(), 10);
        out.push({ n: first, text: l.slice(mm[0].length) });
      } else {
        out.push({ n: -1, text: l }); // 续行（折行显示）
      }
    }
    return out;
  }
  const start = fc && fc.startLine > 0 ? fc.startLine : 1;
  return lines.map((text, i) => ({ n: start + i, text }));
}

// memo：m 来自会话数据（引用稳定），父级因轮询/状态重渲染时不重新分行、不重建 DOM。
export const FileView = memo(function FileView({ m }: { m: Message }) {
  const inp = inputObj(m);
  const filePath = typeof inp.file_path === "string" ? inp.file_path : "";
  const lines = useMemo(() => renderLines(m), [m]);
  const bounded = useBoundedRows(lines ?? []);

  if (lines === null) {
    // 非文本输出（错误对象等）退回 JSON
    return (
      <div className="mt-1">
        {filePath && <FileHeader path={filePath} />}
        <JsonView m={m} />
      </div>
    );
  }

  return (
    <div className="mt-1 overflow-hidden rounded-md border border-zinc-800 bg-zinc-950">
      <FileHeader path={filePath} />
      <div className="max-h-96 overflow-auto py-1">
        {bounded.shown.map((l, i) => (
          <div key={i} className="flex font-mono text-xs leading-5">
            <span className="w-12 shrink-0 select-none pr-2 text-right text-zinc-600">
              {l.n > 0 ? l.n : ""}
            </span>
            <span className="whitespace-pre-wrap break-all pr-2 text-zinc-300">
              {l.text || " "}
            </span>
          </div>
        ))}
      </div>
      {bounded.clipped && (
        <ShowAllRowsButton total={bounded.total} onExpand={bounded.expand} />
      )}
    </div>
  );
});

function FileHeader({ path }: { path: string }) {
  return (
    <div className="border-b border-zinc-800 bg-zinc-900/60 px-2 py-1">
      <span className="block truncate font-mono text-xs text-zinc-400">
        {path || "(无文件路径)"}
      </span>
    </div>
  );
}
