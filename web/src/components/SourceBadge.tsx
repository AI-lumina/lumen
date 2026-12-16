// 会话来源徽章（claude-code / codex / zcode / antigravity / 其它）。会话列表与项目「会话」页共用。

export default function SourceBadge({ source }: { source: string }) {
  const cls =
    source === "claude-code"
      ? "border-sky-800 bg-sky-950/60 text-sky-300"
      : source === "codex"
        ? "border-emerald-800 bg-emerald-950/60 text-emerald-300"
        : source === "zcode"
          ? "border-violet-800 bg-violet-950/60 text-violet-300"
          : source === "antigravity"
            ? "border-amber-800 bg-amber-950/60 text-amber-300"
            : "border-zinc-700 bg-zinc-800 text-zinc-400";
  const label =
    source === "zcode"
      ? "ZCode"
      : source === "antigravity"
        ? "Antigravity"
        : source;
  return (
    <span className={`shrink-0 rounded border px-1.5 py-0.5 text-[10px] font-medium ${cls}`}>
      {label}
    </span>
  );
}
