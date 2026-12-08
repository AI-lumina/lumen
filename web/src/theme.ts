// 界面主题（深色默认 / 亮色可切）：切换 = 给 <html> 挂 .light 类，配色由
// index.css 里的变量翻转完成。持久化分两层——桌面壳里存设备本机的
// settings.json（壳每次启动换 origin，localStorage 记不住，见 shell.ts 的
// 说明），请求失败（服务器网页没有这个端点）就退化为 sessionStorage 的
// 标签页内记忆。
//
// 时序上有两条规矩，都是为了「用户刚点的选择不被旧值打回」：
//   - 标签页内记住的就是本次会话最新的选择（每次 applyTheme 都同步写），所以只
//     要它有值就不再问壳——settings.json 的写回是异步的，可能落后一步；
//   - 真要问壳（新会话的第一次）时记下修订号，响应回来时用户若已经切过，就不
//     拿持久化的旧值覆盖。
// 壳出页面时会按 settings.json 给 <html> 预先挂好 .light（internal/uiconsole 的
// injectShell），所以启动第一帧就是对的配色，不会先画深色再翻亮色。

export type Theme = "dark" | "light";

const SESSION_KEY = "lumen.theme";

// revision 每次用户切换主题 +1。
let revision = 0;

/** 当前生效的主题（看 <html> 上的类）。 */
export function appliedTheme(): Theme {
  return document.documentElement.classList.contains("light") ? "light" : "dark";
}

/** 立即应用主题（挂 / 摘 <html> 的 .light 类），并记进标签页内。 */
export function applyTheme(theme: Theme): void {
  document.documentElement.classList.toggle("light", theme === "light");
  try {
    sessionStorage.setItem(SESSION_KEY, theme);
  } catch {
    // 存不下（隐私模式等）只影响标签页内记忆，不影响当前画面
  }
}

/** 标签页内记住的主题（壳里每次启动是新 origin，这个只在会话内有效）。 */
function rememberedTheme(): Theme | null {
  try {
    const v = sessionStorage.getItem(SESSION_KEY);
    return v === "light" || v === "dark" ? v : null;
  } catch {
    return null;
  }
}

/** 启动时调用：先同步应用已有的定论，再（新会话的第一次）问壳要持久化的偏好。 */
export async function loadTheme(): Promise<Theme> {
  const remembered = rememberedTheme();
  if (remembered) {
    applyTheme(remembered);
    return remembered;
  }
  // 没有记忆：以 <html> 上已经生效的为准（壳预挂的 .light），没有就是深色。
  applyTheme(appliedTheme());
  const started = revision;
  try {
    const resp = await fetch("/api/ui-theme", { credentials: "include" });
    if (resp.ok) {
      const data = (await resp.json()) as { theme?: string };
      if (data.theme === "light" || data.theme === "dark") {
        if (revision === started) applyTheme(data.theme);
        return appliedTheme();
      }
    }
  } catch {
    // 服务器网页没有这个端点（404）或网络失败：保持现状
  }
  return appliedTheme();
}

/** 切换主题并尽力持久化（桌面壳写 settings.json；网页形态静默降级）。 */
export function setTheme(theme: Theme): void {
  revision++;
  applyTheme(theme);
  void fetch("/api/ui-theme", {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ theme }),
  }).catch(() => {});
}
