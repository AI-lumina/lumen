// 会话消息流：按 message-segments 语义分段渲染。
// 重要消息 = user / command / 每段最后一条 agent；连续 thinking/tool-call
// 折叠为 "N steps" 可展开组（默认收起）；variant === "steering" 的 user
// 消息内联弱化渲染。锚点 id="m-<index>"（index 为消息在数组中的下标）。

import { useMemo, useState } from "react";
import type { Message } from "../types";
import { RenderTool } from "./renderers";
import { ImagesView } from "./renderers/images";
import { Markdown, ThinkingBlock } from "./renderers/markdown";

type SegmentKind = "user" | "command" | "steering" | "agent-run" | "steps" | "compaction";

interface Segment {
  kind: SegmentKind;
  msgs: number[]; // 消息在 messages 数组中的下标
}

function segment(messages: Message[]): Segment[] {
  const segs: Segment[] = [];
  for (let i = 0; i < messages.length; i++) {
    const m = messages[i];
    const last = segs[segs.length - 1];
    switch (m.type) {
      case "user":
        segs.push({ kind: m.variant === "steering" ? "steering" : "user", msgs: [i] });
        break;
      case "command":
        segs.push({ kind: "command", msgs: [i] });
        break;
      case "agent":
        if (last?.kind === "agent-run") last.msgs.push(i);
        else segs.push({ kind: "agent-run", msgs: [i] });
        break;
      case "thinking":
      case "tool-call":
        if (last?.kind === "steps") last.msgs.push(i);
        else segs.push({ kind: "steps", msgs: [i] });
        break;
      case "compaction-summary":
        segs.push({ kind: "compaction", msgs: [i] });
        break;
    }
  }
  return segs;
}

// 消息级图片（用户粘贴/agent 输出/工具结果携带），非空才渲染。
function MsgImages({ m }: { m: Message }) {
  return m.images && m.images.length > 0 ? <ImagesView imgs={m.images} /> : null;
}

// 工具卡头部的一句话摘要（能提取就提，提取不到只显示工具名）。
function toolBrief(m: Message): string {
  const inp = m.input && typeof m.input === "object" ? (m.input as Record<string, unknown>) : {};
  const s = (k: string) => (typeof inp[k] === "string" ? (inp[k] as string) : "");
  switch (m.toolName) {
    case "Edit":
    case "Write":
    case "Read":
      return s("file_path");
    case "Bash":
      return s("command");
    case "Grep":
      return s("pattern");
    case "TodoWrite":
      return "任务清单";
    default:
      return "";
  }
}

export default function MessageFlow({ messages }: { messages: Message[] }) {
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  const segments = useMemo(() => segment(messages), [messages]);

  function toggleSteps(segIdx: number) {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(segIdx)) next.delete(segIdx);
      else next.add(segIdx);
      return next;
    });
  }

  return (
    <div className="space-y-3">
      {segments.map((seg, si) => {
        const first = messages[seg.msgs[0]];
        switch (seg.kind) {
          case "user":
            return (
              <div
                key={si}
                id={`m-${seg.msgs[0]}`}
                className="rounded-md border-l-2 border-sky-500/60 bg-zinc-900/60 px-3 py-2"
              >
                <div className="whitespace-pre-wrap break-words text-sm text-zinc-100">
                  {first.text}
                </div>
                <MsgImages m={first} />
              </div>
            );
          case "command":
            return (
              <div
                key={si}
                id={`m-${seg.msgs[0]}`}
                className="rounded-md border border-zinc-800 bg-zinc-950 px-3 py-2"
              >
                <p className="mb-1 text-[10px] uppercase tracking-wider text-zinc-600">命令</p>
                <pre className="overflow-x-auto font-mono text-xs text-amber-300">
                  {first.text}
                </pre>
                <MsgImages m={first} />
              </div>
            );
          case "steering":
            return (
              <div key={si} id={`m-${seg.msgs[0]}`} className="px-3">
                <p className="text-xs text-zinc-500 italic">
                  <span className="mr-1 select-none text-zinc-600 not-italic">↳</span>
                  {first.text}
                </p>
                <MsgImages m={first} />
              </div>
            );
          case "agent-run": {
            const lastIdx = seg.msgs.length - 1;
            return (
              <div key={si} id={`m-${seg.msgs[0]}`} className="space-y-2">
                {seg.msgs.map((mi, ai) => {
                  const important = ai === lastIdx;
                  return (
                    <div key={mi} id={`m-${mi}`} className={important ? "" : "px-3"}>
                      <div className={important ? "text-sm text-zinc-100" : "text-xs text-zinc-500"}>
                        {important && messages[mi].text && messages[mi].text!.length > 0 ? (
                          <Markdown text={messages[mi].text!} />
                        ) : (
                          <p className="whitespace-pre-wrap break-words">{messages[mi].text}</p>
                        )}
                      </div>
                      <MsgImages m={messages[mi]} />
                    </div>
                  );
                })}
              </div>
            );
          }
          case "compaction":
            return (
              <div key={si} id={`m-${seg.msgs[0]}`} className="px-3">
                <details>
                  <summary className="cursor-pointer select-none text-xs text-zinc-500 hover:text-zinc-300">
                    ⏏ 历史压缩摘要
                  </summary>
                  <div className="mt-1 border-l-2 border-zinc-800 pl-3 text-xs text-zinc-500">
                    <Markdown text={first.text ?? ""} />
                  </div>
                </details>
              </div>
            );
          case "steps": {
            const isOpen = expanded.has(si);
            const toolNames = seg.msgs
              .map((mi) => messages[mi].toolName)
              .filter((n): n is string => !!n);
            return (
              <div key={si} id={`m-${seg.msgs[0]}`}>
                <button
                  type="button"
                  onClick={() => toggleSteps(si)}
                  className="flex items-center gap-2 rounded-md border border-zinc-800 bg-zinc-900/40 px-3 py-1.5 text-xs text-zinc-400 hover:border-zinc-700 hover:text-zinc-200"
                >
                  <span className="select-none text-zinc-600">{isOpen ? "▾" : "▸"}</span>
                  <span>
                    {seg.msgs.length} steps
                    {toolNames.length > 0 && (
                      <span className="ml-2 text-zinc-600">
                        {toolNames.slice(0, 4).join(" · ")}
                        {toolNames.length > 4 ? " · …" : ""}
                      </span>
                    )}
                  </span>
                </button>
                {isOpen && (
                  <div className="mt-1 space-y-2 border-l-2 border-zinc-800 pl-3">
                    {seg.msgs.map((mi) => {
                      const m = messages[mi];
                      if (m.type === "thinking") {
                        return (
                          <div key={mi} id={`m-${mi}`}>
                            <ThinkingBlock text={m.text ?? ""} />
                          </div>
                        );
                      }
                      return (
                        <div key={mi} id={`m-${mi}`} className="rounded-md border border-zinc-800 bg-zinc-900/30 px-3 py-2">
                          <p className="text-xs font-medium text-zinc-300">
                            <span className="text-zinc-500">🛠</span>{" "}
                            {m.toolName ?? "(unknown)"}
                            {toolBrief(m) && (
                              <span className="ml-2 font-normal text-zinc-500">{toolBrief(m)}</span>
                            )}
                          </p>
                          {RenderTool(m)}
                          {m.error && (
                            <pre className="mt-1 rounded-md border border-red-900/60 bg-red-950/40 px-2 py-1.5 font-mono text-xs whitespace-pre-wrap break-all text-red-300">
                              {m.error}
                            </pre>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          }
        }
      })}
    </div>
  );
}
