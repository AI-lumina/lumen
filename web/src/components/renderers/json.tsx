// 兜底渲染：任意工具的 input/output 以 pretty JSON 展示，<details> 可折叠。

import type { Message } from "../../types";
import { clampOutput, MAX_RENDER_CHARS } from "../../lib/format";

function pretty(v: unknown): { text: string; truncated: boolean } {
  try {
    return clampOutput(JSON.stringify(v, null, 2));
  } catch {
    return clampOutput(String(v));
  }
}

function Section({ label, value }: { label: string; value: unknown }) {
  if (value === undefined || value === null) return null;
  const p = pretty(value);
  return (
    <details className="mt-1">
      <summary className="cursor-pointer select-none text-xs text-zinc-500 hover:text-zinc-300">
        {label}
      </summary>
      {p.truncated && (
        <p className="mt-1 text-xs text-yellow-600">
          输出已截断（超过 {MAX_RENDER_CHARS.toLocaleString()} 字符）
        </p>
      )}
      <pre className="mt-1 max-h-64 overflow-auto rounded-md border border-zinc-800 bg-zinc-950 px-2 py-1.5 font-mono text-xs whitespace-pre-wrap break-all text-zinc-300">
        {p.text}
      </pre>
    </details>
  );
}

export function JsonView({ m }: { m: Message }) {
  const hasInput = m.input !== undefined && m.input !== null;
  const hasOutput = m.output !== undefined && m.output !== null;
  if (!hasInput && !hasOutput) return null;
  return (
    <div className="mt-1">
      {hasInput && <Section label="输入 JSON" value={m.input} />}
      {hasOutput && <Section label="输出 JSON" value={m.output} />}
    </div>
  );
}
