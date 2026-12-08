// 两步确认按钮：第一次点进入「确认」态（文案换成 confirmLabel、换成 confirmClassName
// 的样式），再点一次才真的执行；几秒不动自动还原。用于后果较重的动作——退出登录
//（= lumen logout，会清采集指纹）、关闭对账并卸载、装 / 卸 hook。不依赖
// window.confirm：桌面壳的 WebView 里不保证有原生对话框，而且就地变红的按钮比弹窗
// 更清楚「是哪一个按钮」。

import { useEffect, useRef, useState, type ReactNode } from "react";

export default function ConfirmButton({
  onConfirm,
  confirmLabel = "再点一次确认",
  className = "",
  confirmClassName,
  disabled = false,
  title,
  seconds = 4,
  children,
}: {
  onConfirm: () => void;
  confirmLabel?: ReactNode;
  /** 平时的样式。 */
  className?: string;
  /** 确认态的样式（通常是同一个按钮的红色版）；缺省与平时相同。 */
  confirmClassName?: string;
  disabled?: boolean;
  title?: string;
  /** 确认态保持多少秒后自动还原。 */
  seconds?: number;
  children: ReactNode;
}) {
  const [armed, setArmed] = useState(false);
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  function onClick() {
    if (!armed) {
      setArmed(true);
      timer.current = window.setTimeout(() => setArmed(false), seconds * 1000);
      return;
    }
    window.clearTimeout(timer.current);
    setArmed(false);
    onConfirm();
  }

  return (
    <button
      type="button"
      disabled={disabled}
      title={title}
      className={armed ? (confirmClassName ?? className) : className}
      onClick={onClick}
    >
      {armed ? confirmLabel : children}
    </button>
  );
}
