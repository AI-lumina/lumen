// 通用右键上下文菜单：Portal 挂到 document.body，自动防视口溢出，支持亮/暗主题变量翻转。
// 交互：点击菜单外 / Esc / 窗口缩放 / 页面滚动时自动关闭。

import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import { computeMenuPosition } from "../lib/session-tree";

export type ContextMenuItem =
  | {
      type: "separator";
      key: string;
    }
  | {
      type?: "action";
      key: string;
      label: string;
      icon?: ReactNode;
      tone?: "default" | "sky" | "emerald";
      disabled?: boolean;
      hint?: string;
      onSelect: () => void;
    };

export interface ContextMenuProps {
  x: number;
  y: number;
  header?: string;
  items: ContextMenuItem[];
  onClose: () => void;
}

const TONE_CLS: Record<"default" | "sky" | "emerald", string> = {
  default: "text-zinc-200 hover:bg-zinc-800/80 hover:text-zinc-100",
  sky: "text-sky-400 hover:bg-zinc-800/80 hover:text-sky-300",
  emerald: "text-emerald-400 hover:bg-zinc-800/80 hover:text-emerald-300",
};

export default function ContextMenu({ x, y, header, items, onClose }: ContextMenuProps) {
  const menuRef = useRef<HTMLDivElement | null>(null);
  const [pos, setPos] = useState<{ left: number; top: number }>(() =>
    computeMenuPosition(x, y, 208, items.length * 34 + (header ? 32 : 12), window.innerWidth, window.innerHeight),
  );

  // 渲染后按真实宽高重算一次，保证靠近屏幕右/下边缘时不溢出。
  useLayoutEffect(() => {
    const el = menuRef.current;
    if (!el) return;
    const rect = el.getBoundingClientRect();
    setPos(computeMenuPosition(x, y, rect.width, rect.height, window.innerWidth, window.innerHeight));
  }, [x, y, items.length, header]);

  useEffect(() => {
    function handlePointerDown(e: PointerEvent) {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        onClose();
      }
    }
    function handleKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        e.preventDefault();
        onClose();
      }
    }
    function handleCloseOnViewportChange() {
      onClose();
    }

    window.addEventListener("pointerdown", handlePointerDown, true);
    window.addEventListener("keydown", handleKeyDown);
    window.addEventListener("resize", handleCloseOnViewportChange);
    window.addEventListener("scroll", handleCloseOnViewportChange, true);
    return () => {
      window.removeEventListener("pointerdown", handlePointerDown, true);
      window.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener("resize", handleCloseOnViewportChange);
      window.removeEventListener("scroll", handleCloseOnViewportChange, true);
    };
  }, [onClose]);

  return createPortal(
    <div
      ref={menuRef}
      role="menu"
      onContextMenu={(e) => e.preventDefault()}
      style={{ left: pos.left, top: pos.top }}
      className="fixed z-50 min-w-[200px] max-w-[260px] rounded-lg border border-zinc-700/80 bg-zinc-900 py-1 shadow-2xl ring-1 ring-black/20"
    >
      {header && (
        <div
          className="mb-0.5 truncate border-b border-zinc-800 px-3 py-1.5 text-[11px] font-medium text-zinc-400"
          title={header}
        >
          {header}
        </div>
      )}
      {items.map((item) => {
        if (item.type === "separator") {
          return <div key={item.key} role="separator" className="my-1 border-t border-zinc-800" />;
        }
        const tone = item.tone ?? "default";
        return (
          <button
            key={item.key}
            type="button"
            role="menuitem"
            disabled={item.disabled}
            title={item.hint}
            onClick={() => {
              if (item.disabled) return;
              onClose();
              item.onSelect();
            }}
            className={`flex w-full items-center gap-2 px-3 py-1.5 text-left text-xs transition-colors ${
              item.disabled
                ? "cursor-not-allowed text-zinc-600"
                : TONE_CLS[tone]
            }`}
          >
            {item.icon && <span className="flex h-3.5 w-3.5 shrink-0 items-center justify-center">{item.icon}</span>}
            <span className="min-w-0 flex-1 truncate">{item.label}</span>
            {item.disabled && item.hint && (
              <span className="shrink-0 text-[10px] text-zinc-600">不可用</span>
            )}
          </button>
        );
      })}
    </div>,
    document.body,
  );
}
