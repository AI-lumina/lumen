// 会话消息流：按 message-segments 语义分段渲染。
// 重要消息 = user / command / 每段最后一条 agent；连续 thinking/tool-call
// 折叠为 "N steps" 可展开组（默认收起）；variant === "steering" 的 user
// 消息内联弱化渲染。锚点 id="m-<index>"（index 为消息在数组中的下标）。
//
// 渐进渲染：大会话一次性渲染会把主线程卡住一两秒以上——无头 Chrome 实测 5000 条消息
// （1335 段）首帧要 1.5–2.2 秒，期间是单个长任务。所以超过 initialSegments 的会话先
// 渲染开头一批，滚到附近再渲染下一批；没渲染的部分用估高的占位撑出滚动条。每段各自
// memo（往下多渲染一批时前面已渲染的不重来），再套 content-visibility: auto，浏览器
// 跳过视口外那段的布局与绘制。
//
// 代价要说清楚：还没渲染的部分浏览器 Ctrl+F 搜不到、打印不到，所以阈值放得比较宽
//（initialSegments），常规会话照旧一次渲染完，只有本来就会卡的大会话才走这条路。

import { memo, useCallback, useEffect, useMemo, useRef, useState } from "react";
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

// 首屏直接渲染的段数 / 每次往下多渲染的段数 / 未渲染每段的估高（px，只用来撑滚动条）
// / 占位距视口多远（px）就开始渲染下一批。
//
// 首屏 400 段是量出来的：80 / 240 / 400 段的首帧都在 170–330ms（取数、解析 JSON、
// 懒加载 markdown 分包这些固定开销占大头），最长任务 60–140ms；索性放宽，少牺牲
// Ctrl+F。每批 160 段则是为了滚动顺：一批一个任务，压在 70ms 上下。
//
// 两处估高（这里的 segmentEstHeight 与下面的 contain-intrinsic-size）要一致：合成会话
// 实测平均段高约 105px，取 120px。差得远的话，一批渲染完文档高度会跳一下。
const initialSegments = 400;
const segmentChunk = 160;
const segmentEstHeight = 120;
const renderLookahead = 1600;

// content-visibility: auto 让浏览器跳过视口外那段的布局与绘制；auto 120px 让滚动条
// 在渲染前后都有个合理估计（排版过就用实际高度）。
const segmentVisibility = "[content-visibility:auto] [contain-intrinsic-size:auto_120px]";

// 消息级图片（用户粘贴/agent 输出/工具结果携带），非空才渲染。
function MsgImages({ m }: { m: Message }) {
  return m.images && m.images.length > 0 ? <ImagesView imgs={m.images} /> : null;
}

// 历史压缩摘要：折叠的 <details>。正文 markdown 与 ThinkingBlock 同理——折叠时不挂载
//（压缩摘要往往很长），首次展开才挂载、之后保持挂载。
function CompactionBlock({ text }: { text: string }) {
  const [opened, setOpened] = useState(false);
  return (
    <details onToggle={(e) => setOpened(e.currentTarget.open)}>
      <summary className="cursor-pointer select-none text-xs text-zinc-500 hover:text-zinc-300">
        ⏏ 历史压缩摘要
      </summary>
      <div className="mt-1 border-l-2 border-zinc-800 pl-3 text-xs text-zinc-500">
        {opened && <Markdown text={text} />}
      </div>
    </details>
  );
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

interface SegmentViewProps {
  seg: Segment;
  si: number; // 段下标，展开状态的键
  messages: Message[];
  isOpen: boolean;
  onToggle: (si: number) => void;
}

// 一段 = 外层一个 content-visibility 容器 + 段内容。props 都是稳定引用（messages、
// seg 来自 useMemo，onToggle 来自 useCallback），所以多渲染一批时已渲染的段直接跳过。
const SegmentView = memo(function SegmentView({ seg, si, messages, isOpen, onToggle }: SegmentViewProps) {
  const first = messages[seg.msgs[0]];
  switch (seg.kind) {
    case "user":
      return (
        <div className={segmentVisibility}>
          <div
            id={`m-${seg.msgs[0]}`}
            className="rounded-md border-l-2 border-sky-500/60 bg-zinc-900/60 px-3 py-2"
          >
            <div className="whitespace-pre-wrap break-words text-sm text-zinc-100">{first.text}</div>
            <MsgImages m={first} />
          </div>
        </div>
      );
    case "command":
      return (
        <div className={segmentVisibility}>
          <div
            id={`m-${seg.msgs[0]}`}
            className="rounded-md border border-zinc-800 bg-zinc-950 px-3 py-2"
          >
            <p className="mb-1 text-[10px] uppercase tracking-wider text-zinc-600">命令</p>
            <pre className="overflow-x-auto font-mono text-xs text-amber-300">{first.text}</pre>
            <MsgImages m={first} />
          </div>
        </div>
      );
    case "steering":
      return (
        <div className={segmentVisibility}>
          <div id={`m-${seg.msgs[0]}`} className="px-3">
            <p className="text-xs text-zinc-500 italic">
              <span className="mr-1 select-none text-zinc-600 not-italic">↳</span>
              {first.text}
            </p>
            <MsgImages m={first} />
          </div>
        </div>
      );
    case "agent-run": {
      const lastIdx = seg.msgs.length - 1;
      return (
        <div className={segmentVisibility}>
          <div id={`m-${seg.msgs[0]}`} className="space-y-2">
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
        </div>
      );
    }
    case "compaction":
      return (
        <div className={segmentVisibility}>
          <div id={`m-${seg.msgs[0]}`} className="px-3">
            <CompactionBlock text={first.text ?? ""} />
          </div>
        </div>
      );
    case "steps": {
      const toolNames = seg.msgs
        .map((mi) => messages[mi].toolName)
        .filter((n): n is string => !!n);
      return (
        <div className={segmentVisibility}>
          <div id={`m-${seg.msgs[0]}`}>
            <button
              type="button"
              onClick={() => onToggle(si)}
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
                    <div
                      key={mi}
                      id={`m-${mi}`}
                      className="rounded-md border border-zinc-800 bg-zinc-900/30 px-3 py-2"
                    >
                      <p className="text-xs font-medium text-zinc-300">
                        <span className="text-zinc-500">🛠</span> {m.toolName ?? "(unknown)"}
                        {toolBrief(m) && (
                          <span className="ml-2 font-normal text-zinc-500">{toolBrief(m)}</span>
                        )}
                      </p>
                      <RenderTool m={m} />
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
        </div>
      );
    }
  }
});

// MoreSentinel 是还没渲染那部分的占位：按估高撑出滚动条，进入视口附近就请再渲染一批。
function MoreSentinel({ remaining, onNear }: { remaining: number; onNear: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (typeof IntersectionObserver === "undefined") {
      onNear(); // 不支持 IntersectionObserver：退化为全部渲染
      return;
    }
    const io = new IntersectionObserver(
      (entries) => {
        if (entries.some((e) => e.isIntersecting)) onNear();
      },
      { rootMargin: `${renderLookahead}px 0px` },
    );
    io.observe(el);
    return () => io.disconnect();
  }, [remaining, onNear]);
  return <div ref={ref} style={{ height: remaining * segmentEstHeight }} aria-hidden="true" />;
}

// memo：messages 引用在轮询/父级状态变化间保持稳定（来自查询缓存），父级重渲染时
// 整条消息流（分段、markdown、工具卡）整体跳过。
export default memo(function MessageFlow({ messages }: { messages: Message[] }) {
  const [expanded, setExpanded] = useState<Set<number>>(new Set());
  const segments = useMemo(() => segment(messages), [messages]);
  const [limit, setLimit] = useState(initialSegments);
  const seenLength = useRef(messages.length);

  // 换成更短的会话时从头渲染；同一会话追加消息不重置——否则刷新一次，
  // 用户已经滚到的位置就塌回去了。
  useEffect(() => {
    if (messages.length < seenLength.current) setLimit(initialSegments);
    seenLength.current = messages.length;
  }, [messages]);

  const total = segments.length;
  const renderMore = useCallback(() => setLimit((l) => Math.min(total, l + segmentChunk)), [total]);
  const toggleSteps = useCallback((si: number) => {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(si)) next.delete(si);
      else next.add(si);
      return next;
    });
  }, []);

  return (
    <div className="space-y-3">
      {segments.slice(0, limit).map((seg, si) => (
        <SegmentView
          key={si}
          seg={seg}
          si={si}
          messages={messages}
          isOpen={expanded.has(si)}
          onToggle={toggleSteps}
        />
      ))}
      {limit < total && <MoreSentinel remaining={total - limit} onNear={renderMore} />}
    </div>
  );
});
