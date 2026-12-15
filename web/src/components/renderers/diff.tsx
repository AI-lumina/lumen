// Edit/Write 的 diff 渲染：逐行 +绿 / −红 / 上下文灰；修改对（相邻 -/+ 行）做词级高亮；
// 行号沟槽（旧/新双列）。M2 不引 @pierre/diffs 等重渲染库（计划约定），词级 diff 为内置实现。
//
// 数据来源约定（claudecode/convert.go rewriteEditInput）：
//   - Edit input 为后端改写后的 {file_path, diff[, lineOffset]}：diff 是拍平的补丁行
//     （无 @@ 头），lineOffset = 首个 hunk 的 oldStart。首个 hunk 内 old/new 起点对齐
//     （hunk 之前两文件内容一致），故两列都从 lineOffset 起编；多 hunk 被后端拍平拼接、
//     只保留首个 oldStart，第二个 hunk 起行号会漂移（已知数据限制，不在此修）。
//   - Write input 为 {file_path, content}，content 整体当作新增行渲染（new 列 1 起始）。
//   - 若 diff 带完整 "@@ -a,b +c,d @@" 头（有来源透传 unified diff 时），按头解析、
//     跨 hunk 单调编号；count 为 0 时语义是"在第 a 行之后"，故 a+1 起编号。

import { memo, useMemo, type ReactNode } from "react";
import type { Message } from "../../types";
import { ShowAllRowsButton, useBoundedRows } from "./bounded";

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

// ---------------------------------------------------------------------------
// 词级 diff：按空白分词（保留分隔符）+ 双指针贪心重同步，无库依赖（~30 行）。
// 失配时在 LOOKAHEAD 窗口内找重同步点：wa 后方某词等于 wb[j] → 中间段全是 del；
// wb 后方某词等于 wa[i] → 中间段全是 add；取更近者。窗口外按"替换"成对推进。
// 复杂度 O(n·LOOKAHEAD)，对工具 diff 的行对（几行文本）足够。

const WORD_LOOKAHEAD = 8;

export type WordPart = { text: string; kind: "equ" | "del" | "add" };

export function wordDiff(a: string, b: string): WordPart[] {
  const wa = a.split(/(\s+)/);
  const wb = b.split(/(\s+)/);
  const out: WordPart[] = [];
  const push = (text: string, kind: WordPart["kind"]) => {
    if (text === "") return;
    const last = out[out.length - 1];
    if (last && last.kind === kind) last.text += text;
    else out.push({ text, kind });
  };
  let i = 0;
  let j = 0;
  while (i < wa.length && j < wb.length) {
    if (wa[i] === wb[j]) {
      push(wa[i], "equ");
      i++;
      j++;
      continue;
    }
    let delTo = -1; // wa 侧向前走 d 步后能与 wb[j] 对齐
    let addTo = -1; // wb 侧向前走 d 步后能与 wa[i] 对齐
    for (let d = 1; d <= WORD_LOOKAHEAD; d++) {
      if (delTo < 0 && i + d < wa.length && wa[i + d] === wb[j]) delTo = d;
      if (addTo < 0 && j + d < wb.length && wa[i] === wb[j + d]) addTo = d;
      if (delTo >= 0 && addTo >= 0) break;
    }
    if (delTo >= 0 && (addTo < 0 || delTo <= addTo)) {
      for (let k = i; k < i + delTo; k++) push(wa[k], "del");
      i += delTo;
    } else if (addTo >= 0) {
      for (let k = j; k < j + addTo; k++) push(wb[k], "add");
      j += addTo;
    } else {
      // 窗口内无重同步：按替换处理（del + add 成对推进）
      push(wa[i], "del");
      push(wb[j], "add");
      i++;
      j++;
    }
  }
  while (i < wa.length) push(wa[i++], "del");
  while (j < wb.length) push(wb[j++], "add");
  return out;
}

// 词级高亮仅当两行确有公共部分（避免把完全不相关的 -/+ 行对涂满色块）：
// equ 文本占比过低（<30%）返回 null，退回整行底色。
function pairParts(delText: string, addText: string): WordPart[] | null {
  const parts = wordDiff(delText, addText);
  let equ = 0;
  let total = 0;
  for (const p of parts) {
    total += p.text.length;
    if (p.kind === "equ") equ += p.text.length;
  }
  return total > 0 && equ / total >= 0.3 ? parts : null;
}

// ---------------------------------------------------------------------------
// 行号沟槽。锚点优先级（缺失 hunk 头时的策略，见文件头注释）：
//   @@ 头 > lineOffset（Edit）> 全 + 行时 new 列 1 起始（Write）> 不渲染行号。

const HUNK_RE = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;

interface GutterCell {
  old: number | null;
  new: number | null;
}

function computeGutter(lines: string[], lineOffset: number | null): GutterCell[] | null {
  let o = 0;
  let n = 0;
  if (lines.some((l) => HUNK_RE.test(l))) {
    o = 0; // 遇到 @@ 头时重置
    n = 0;
  } else if (lineOffset !== null && lineOffset > 0) {
    o = lineOffset;
    n = lineOffset;
  } else if (lines.length > 0 && lines.every((l) => l.startsWith("+"))) {
    n = 1; // Write：整个文件都是新增
  } else {
    return null; // 无锚点的混合 diff：宁可不显示行号，也不编造
  }
  const cells: GutterCell[] = [];
  for (const l of lines) {
    const cell: GutterCell = { old: null, new: null };
    const hm = l.match(HUNK_RE);
    if (hm) {
      const a = parseInt(hm[1], 10);
      const b = hm[2] !== undefined ? parseInt(hm[2], 10) : 1;
      const c = parseInt(hm[3], 10);
      const d = hm[4] !== undefined ? parseInt(hm[4], 10) : 1;
      o = a + (b === 0 ? 1 : 0);
      n = c + (d === 0 ? 1 : 0);
    } else if (l.startsWith("\\")) {
      // "\ No newline at end of file"：元信息，不占行号
    } else if (l.startsWith("+")) {
      if (n > 0) cell.new = n++;
    } else if (l.startsWith("-")) {
      if (o > 0) cell.old = o++;
    } else {
      // 上下文行（含被去掉前导空格的空行）：双列都推进
      if (o > 0) cell.old = o++;
      if (n > 0) cell.new = n++;
    }
    cells.push(cell);
  }
  return cells;
}

// ---------------------------------------------------------------------------
// 行模型：meta（@@ / \ 行）原样弱化显示；code 行要么整行底色，要么挂词级 parts。

interface MetaRow {
  t: "meta";
  line: string;
}

interface CodeRow {
  t: "code";
  line: string;
  cell: GutterCell | null;
  parts: WordPart[] | null; // 与 addText 对齐的词序列（del/add 两侧共用同一份）
  side: "del" | "add" | null; // 该行在修改对中的角色；null = 整行底色
}

type Row = MetaRow | CodeRow;

function buildRows(
  lines: string[],
  lineOffset: number | null,
): { rows: Row[]; hasGutter: boolean } {
  const cells = computeGutter(lines, lineOffset);
  const rows: Row[] = lines.map((line, i) => {
    if (line.startsWith("@@") || line.startsWith("\\")) {
      return { t: "meta", line };
    }
    return { t: "code", line, cell: cells ? cells[i] : null, parts: null, side: null };
  });

  // 修改对：连续 "-" 行段后紧跟 "+" 行段（同一文件上下文），按下标配对做词级高亮；
  // 段长不等时只配对前 min(两段长) 行，余行保持整行底色。
  let i = 0;
  while (i < rows.length) {
    if (rows[i].t !== "code" || !rows[i].line.startsWith("-")) {
      i++;
      continue;
    }
    const delStart = i;
    while (i < rows.length && rows[i].t === "code" && rows[i].line.startsWith("-")) i++;
    const delEnd = i;
    const addStart = i;
    while (i < rows.length && rows[i].t === "code" && rows[i].line.startsWith("+")) i++;
    const addEnd = i;
    const pairs = Math.min(delEnd - delStart, addEnd - addStart);
    for (let k = 0; k < pairs; k++) {
      const dr = rows[delStart + k] as CodeRow;
      const ar = rows[addStart + k] as CodeRow;
      const parts = pairParts(dr.line.slice(1), ar.line.slice(1));
      if (parts) {
        dr.parts = parts;
        dr.side = "del";
        ar.parts = parts;
        ar.side = "add";
      }
    }
    // add 段后可能再接 del 段（交错变更），外层循环从 addEnd 继续
  }
  return { rows, hasGutter: cells !== null };
}

function lineClass(l: string): string {
  if (l.startsWith("+")) return "bg-emerald-950/50 text-emerald-300";
  if (l.startsWith("-")) return "bg-red-950/50 text-red-300";
  return "text-zinc-400";
}

// 修改对行：不再整行涂底色，改为词级标记（del 词 bg-red-900/50、add 词 bg-emerald-900/50），
// 行首 +/− 与行文字色保留；equ 词不上色（GitHub 风格）。
function rowContent(r: Row): ReactNode {
  if (r.t === "meta") return r.line || " ";
  const { line, parts, side } = r;
  if (!parts || !side) return line || " ";
  const body = line.slice(1);
  return (
    <>
      <span className="select-none">{line.charAt(0)}</span>
      {parts.map((p, idx) =>
        p.kind === side ? (
          <span
            key={idx}
            className={side === "del" ? "rounded-sm bg-red-900/50" : "rounded-sm bg-emerald-900/50"}
          >
            {p.text}
          </span>
        ) : (
          <span key={idx}>{p.text}</span>
        ),
      )}
      {body === "" && " "}
    </>
  );
}

// memo：m 来自会话数据（引用稳定），父级因轮询/状态重渲染时不重算行模型、不重建 DOM。
export const DiffView = memo(function DiffView({ m }: { m: Message }) {
  const inp = inputObj(m);
  const filePath = typeof inp.file_path === "string" ? inp.file_path : "";
  const lineOffset = typeof inp.lineOffset === "number" ? inp.lineOffset : null;
  const { rows, hasGutter, added, removed } = useMemo(() => {
    const built = buildRows(diffLinesOf(m), lineOffset);
    let addCnt = 0;
    let remCnt = 0;
    for (const r of built.rows) {
      if (r.t === "code") {
        if (r.line.startsWith("+")) addCnt++;
        else if (r.line.startsWith("-")) remCnt++;
      }
    }
    return { rows: built.rows, hasGutter: built.hasGutter, added: addCnt, removed: remCnt };
  }, [m, lineOffset]);
  // 行数上不设防的大 diff（整文件 Write 等）一样会撑爆 DOM：先渲染前 MAX_ROWS 行。
  // +added/−removed 统计仍按全量行算，与截断前一致。
  const bounded = useBoundedRows(rows);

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
        {rows.length === 0 && (
          <p className="px-2 py-1 text-xs text-zinc-600">（空 diff）</p>
        )}
        {bounded.shown.map((r, i) => {
          const cell = r.t === "code" ? r.cell : null;
          const oldN = cell?.old ?? "";
          const newN = cell?.new ?? "";
          const cls =
            r.t === "meta"
              ? "italic text-zinc-500"
              : r.parts && r.side
                ? r.side === "del"
                  ? "text-red-300"
                  : "text-emerald-300"
                : lineClass(r.line);
          return (
            <div key={i} className={`flex px-2 font-mono text-xs leading-5 ${cls}`}>
              {hasGutter && (
                <>
                  <span className="w-10 shrink-0 select-none pr-1 text-right text-zinc-600">
                    {oldN}
                  </span>
                  <span className="w-10 shrink-0 select-none pr-2 text-right text-zinc-600">
                    {newN}
                  </span>
                </>
              )}
              <span className="min-w-0 whitespace-pre-wrap break-all pr-2">
                {rowContent(r)}
              </span>
            </div>
          );
        })}
      </div>
      {bounded.clipped && <ShowAllRowsButton total={bounded.total} onExpand={bounded.expand} />}
      {lineOffset !== null && (
        <div className="border-t border-zinc-800 px-2 py-1 text-[10px] text-zinc-600">
          旧起始行 {lineOffset}
        </div>
      )}
    </div>
  );
});
