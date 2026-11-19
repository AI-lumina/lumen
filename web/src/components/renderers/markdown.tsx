// react-markdown + remark-gfm 封装：agent/thinking 文本渲染。
// 未引 @tailwindcss/typography，用 [&_x] 任意变体给 markdown 元素手工上样式。

import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";

const MD_CLASS =
  "[&_p]:my-1.5 [&_p:first-child]:mt-0 [&_p:last-child]:mb-0 " +
  "[&_ul]:my-1.5 [&_ul]:list-disc [&_ol]:my-1.5 [&_ol]:list-decimal [&_li]:ml-5 [&_li]:my-0.5 " +
  "[&_a]:text-sky-400 [&_a]:underline [&_a:hover]:text-sky-300 " +
  "[&_h1]:mb-1 [&_h1]:mt-3 [&_h1]:text-base [&_h1]:font-semibold " +
  "[&_h2]:mb-1 [&_h2]:mt-3 [&_h2]:text-sm [&_h2]:font-semibold " +
  "[&_h3]:mb-1 [&_h3]:mt-2 [&_h3]:text-sm [&_h3]:font-semibold " +
  "[&_code]:rounded [&_code]:bg-zinc-800 [&_code]:px-1 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-[0.85em] [&_code]:text-amber-300 " +
  "[&_pre]:my-2 [&_pre]:overflow-x-auto [&_pre]:rounded-md [&_pre]:bg-zinc-950 [&_pre]:border [&_pre]:border-zinc-800 [&_pre]:p-3 [&_pre]:text-xs " +
  "[&_pre_code]:bg-transparent [&_pre_code]:p-0 [&_pre_code]:text-zinc-300 " +
  "[&_blockquote]:border-l-2 [&_blockquote]:border-zinc-700 [&_blockquote]:pl-3 [&_blockquote]:text-zinc-400 " +
  "[&_hr]:my-3 [&_hr]:border-zinc-800 " +
  "[&_table]:my-2 [&_table]:w-full [&_table]:text-xs " +
  "[&_th]:border [&_th]:border-zinc-700 [&_th]:px-2 [&_th]:py-1 [&_th]:text-left [&_th]:font-medium " +
  "[&_td]:border [&_td]:border-zinc-800 [&_td]:px-2 [&_td]:py-1";

export function Markdown({ text }: { text: string }) {
  return (
    <div className={MD_CLASS}>
      <ReactMarkdown remarkPlugins={[remarkGfm]}>{text}</ReactMarkdown>
    </div>
  );
}

// thinking 块：默认折叠的 <details>，展开后 muted markdown。
export function ThinkingBlock({ text }: { text: string }) {
  return (
    <details className="group my-1">
      <summary className="cursor-pointer select-none text-xs text-zinc-500 hover:text-zinc-300">
        ◆ 思考过程
      </summary>
      <div className="mt-1 border-l-2 border-zinc-800 pl-3 text-xs text-zinc-500">
        <Markdown text={text} />
      </div>
    </details>
  );
}
