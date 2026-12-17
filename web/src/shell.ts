// 壳标记：桌面客户端（lumen ui）出的页面在 <html> 上带两个属性——data-lumen-shell="1"
// 与 data-lumen-host（这台设备当前的服务器地址，未登录为空）。服务器网页出的页面没有
// 这两个属性：同一份界面靠它们知道「自己在壳里」，据此多出服务器地址一栏、顶栏的
// 「本机」入口，登录 / 注销改走壳的本机端点（设计
// docs/superpowers/specs/2026-12-05-lumen-desktop-shell-design.md §3）。
// 标记由壳在出 index.html 时写进根标签（uiconsole.injectShell）。

const root = document.documentElement.dataset;

/** 是否运行在桌面壳（lumen ui）里。 */
export const inShell = root.lumenShell === "1";

/** 这台设备当前的服务器地址（登录页预填用）；未登录或不在壳里为空串。 */
export const shellHost = inShell ? (root.lumenHost ?? "") : "";

/** 壳内登录 / 注销 / 服务器设置 / 壳信息的端点（服务器网页上没有）。 */
export const SHELL_INFO_PATH = "/api/shell";
export const SHELL_SERVER_PATH = "/api/shell/server";
export const SHELL_LOGIN_PATH = "/api/shell/login";
export const SHELL_LOGOUT_PATH = "/api/shell/logout";

/** GET /api/shell 的返回形态。 */
export interface ShellInfo {
  shell: boolean;
  host?: string;
  defaultHost?: string;
  loggedIn: boolean;
  deviceReady?: boolean;
  deviceId?: string;
  watchRunning?: boolean;
}

// 本次启动内最近一次登录用过的服务器地址。壳每次启动换一个随机主机名，浏览器的
// 本地存储跟着 origin 走（不跨启动留存），所以 sessionStorage 就够：退出后马上再
// 登录不用重填地址；跨启动由登录页的预填（当前地址 → 内置默认）兜底。
const LAST_SERVER_KEY = "lumen.lastServer";

export function rememberServer(host: string): void {
  try {
    sessionStorage.setItem(LAST_SERVER_KEY, host);
  } catch {
    // 存不下（隐私模式等）只是少一次预填，不影响登录
  }
}

export function lastServer(): string {
  try {
    return sessionStorage.getItem(LAST_SERVER_KEY) ?? "";
  } catch {
    return "";
  }
}
