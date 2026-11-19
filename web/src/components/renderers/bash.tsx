// Bash 渲染：命令 code block；输出 pre；剥离 ANSI 转义序列。
// output 形态：字符串、{stdout, stderr} 或其他 JSON。

import type { Message } from "../../types";
import { JsonView } from "./json";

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

export function BashView({ m }: { m: Message }) {
  const inp = inputObj(m);
  const command = typeof inp.command === "string" ? inp.command : "";
  const out = m.output;

  let stdout: string | null = null;
  let stderr: string | null = null;
  let fallbackJson: unknown = null;
  if (typeof out === "string") {
    stdout = stripAnsi(out);
  } else if (out && typeof out === "object") {
    const o = out as Record<string, unknown>;
    if (typeof o.stdout === "string" || typeof o.stderr === "string") {
      stdout = typeof o.stdout === "string" ? stripAnsi(o.stdout) : null;
      stderr = typeof o.stderr === "string" ? stripAnsi(o.stderr) : null;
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
      {stdout && (
        <pre className="max-h-64 overflow-auto rounded-md border border-zinc-800 bg-zinc-950 px-2 py-1.5 font-mono text-xs whitespace-pre-wrap break-all text-zinc-300">
          {stdout}
        </pre>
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
}
