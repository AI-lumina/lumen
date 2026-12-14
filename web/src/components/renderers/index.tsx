// 渲染注册表：按 toolName 命中特化渲染器，未命中退回 JSON 兜底。
// 新工具支持 = 在 renderers 表里加一行（不散落 if/else）。

import { memo, type ReactElement } from "react";
import type { Message } from "../../types";
import { DiffView } from "./diff";
import { BashView } from "./bash";
import { FileView } from "./file";
import { GrepView } from "./grep";
import { ImagesView } from "./images";
import { JsonView } from "./json";

type ToolRenderer = (m: Message) => ReactElement;

function inputObj(m: Message): Record<string, unknown> {
  return m.input && typeof m.input === "object"
    ? (m.input as Record<string, unknown>)
    : {};
}

// TodoWrite：todos:[{content, status}] 清单（pending / in_progress / completed）。
interface TodoItem {
  content?: unknown;
  status?: unknown;
}

function TodoListView(m: Message): ReactElement {
  const inp = inputObj(m);
  const todos = Array.isArray(inp.todos) ? (inp.todos as TodoItem[]) : [];
  if (todos.length === 0) return <JsonView m={m} />;
  return (
    <ul className="mt-1 space-y-1 text-xs">
      {todos.map((t, i) => {
        const content = typeof t.content === "string" ? t.content : "(空)";
        const status = typeof t.status === "string" ? t.status : "pending";
        return (
          <li key={i} className="flex items-start gap-2">
            <span
              className={
                status === "completed"
                  ? "text-emerald-400"
                  : status === "in_progress"
                    ? "text-amber-400"
                    : "text-zinc-600"
              }
            >
              {status === "completed" ? "☑" : status === "in_progress" ? "◐" : "☐"}
            </span>
            <span
              className={
                status === "completed"
                  ? "text-zinc-500 line-through"
                  : status === "in_progress"
                    ? "text-zinc-200"
                    : "text-zinc-400"
              }
            >
              {content}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

const renderers: Record<string, ToolRenderer> = {
  Edit: (m) => <DiffView m={m} />,
  Write: (m) => <DiffView m={m} />,
  Read: (m) => <FileView m={m} />,
  Grep: (m) => <GrepView m={m} />,
  Bash: (m) => <BashView m={m} />,
  TodoWrite: TodoListView,
};

// RenderTool 按 toolName 查注册表；未命中（或无名）退回 JSON 兜底。
// hasOwn 守卫：toolName 来自上传数据（不受约束），裸索引会命中 Object.prototype
// 上的 "constructor"/"valueOf" 等键导致详情页崩溃。
// 工具输出区尾部追加消息级图片（如随工具结果上传的截图）。
// memo：m 来自会话数据（引用稳定），父级因轮询/状态重渲染时整块工具卡不重渲染。
export const RenderTool = memo(function RenderTool({ m }: { m: Message }): ReactElement {
  const r = m.toolName && Object.hasOwn(renderers, m.toolName) ? renderers[m.toolName] : undefined;
  const body = r ? r(m) : <JsonView m={m} />;
  return m.images && m.images.length > 0 ? (
    <>
      {body}
      <ImagesView imgs={m.images} />
    </>
  ) : (
    body
  );
});
