#!/usr/bin/env bun
// 桌面壳的界面端到端（设计 2026-12-05-lumen-desktop-shell-design.md §8）：经 Chromium
// 的远程调试口（CDP）驱动**真实加载起来的界面**走一遍：登录页（壳里多一栏服务器
// 地址）→ 密码错了怎么说 → 壳内登录 → 会话列表 → 会话详情（经代理的大响应）→
//「本机」页 → 两步确认退出 → 回到登录页且接口 401。每一步留一张截图在工作目录的
// shots/ 下，供人眼复核。两种形态共用这一份：
//
//   window <lumen-wails.exe> <服务器> <用户名> <密码> <工作目录>
//     桌面窗口：自己起 wails 构建（隔离环境由调用方给好），驱动 WebView2 里的页面；
//     调试口走 LUMEN_UI_DEBUG_PORT（Wails 的纯 Go 加载器会清空 WebView2 那个环境
//     变量），端口 UI_CDP_PORT。只在 Windows 上跑。
//   attach <CDP 端口> <服务器> <用户名> <密码> <工作目录>
//     附加到一个已经打开入口 URL 的浏览器（默认构建的浏览器形态：调用方起壳、开
//     无头 Edge/Chrome 并给好 --remote-debugging-port）。
//
// 由 scripts/ui-console-smoke.sh 调用（UI_WINDOW=1 / UI_BROWSER=1），那边负责隔离
// HOME / 配置目录 / LOCALAPPDATA 与服务端。退出码 0 = 通过。

import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const WATCHDOG_MS = Number(process.env.UI_E2E_TIMEOUT_MS ?? 240_000);

const [mode, target, server, username, password, work] = process.argv.slice(2);
if (!mode || !target || !server || !username || !password || !work || (mode !== "window" && mode !== "attach")) {
  console.error(
    "用法：bun ui-window-e2e.ts window <lumen-wails.exe> <服务器> <用户名> <密码> <工作目录>\n" +
      "      bun ui-window-e2e.ts attach <CDP 端口> <服务器> <用户名> <密码> <工作目录>",
  );
  process.exit(2);
}
const CDP_PORT = mode === "attach" ? Number(target) : Number(process.env.UI_CDP_PORT ?? 9377);
const shots = join(work, "shots", mode);
mkdirSync(shots, { recursive: true });

// 页面里的辅助函数（每次整页导航后要重新注入）。
const HELPERS = `
window.__e2e = {
  setInput(el, value) {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  },
  api: (path) => fetch(path, { credentials: 'include' }).then((r) => r.status),
  clickText: (tag, text) => {
    const el = Array.from(document.querySelectorAll(tag)).find((n) => n.textContent.trim() === text);
    if (!el) return false;
    el.click();
    return true;
  },
};`;

class CDP {
  private ws: WebSocket;
  private next = 1;
  private pending = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>();
  readonly exceptions: string[] = [];

  private constructor(ws: WebSocket) {
    this.ws = ws;
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.id && this.pending.has(msg.id)) {
        const p = this.pending.get(msg.id)!;
        this.pending.delete(msg.id);
        if (msg.error) p.reject(new Error(msg.error.message));
        else p.resolve(msg.result);
      } else if (msg.method === "Runtime.exceptionThrown") {
        const d = msg.params.exceptionDetails;
        this.exceptions.push(d.exception?.description ?? d.text);
      }
    });
    // 连接断了（窗口关了 / 浏览器没了）：等回复的请求立刻失败，而不是挂到看门狗。
    ws.addEventListener("close", () => {
      for (const p of this.pending.values()) p.reject(new Error("到调试口的连接断了"));
      this.pending.clear();
    });
  }

  static connect(url: string): Promise<CDP> {
    return new Promise((resolve, reject) => {
      const ws = new WebSocket(url);
      ws.addEventListener("open", () => resolve(new CDP(ws)));
      ws.addEventListener("error", () => reject(new Error(`CDP 连不上 ${url}`)));
    });
  }

  send(method: string, params: object = {}): Promise<unknown> {
    const id = this.next++;
    this.ws.send(JSON.stringify({ id, method, params }));
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }));
  }

  async eval<T>(expression: string): Promise<T> {
    const res = (await this.send("Runtime.evaluate", {
      expression,
      awaitPromise: true,
      returnByValue: true,
    })) as { result: { value?: T; description?: string }; exceptionDetails?: { text: string } };
    if (res.exceptionDetails) throw new Error(`页面里执行出错：${res.exceptionDetails.text}`);
    return res.result.value as T;
  }

  async shot(name: string): Promise<void> {
    const res = (await this.send("Page.captureScreenshot", { format: "png" })) as { data: string };
    writeFileSync(join(shots, `${name}.png`), Buffer.from(res.data, "base64"));
  }
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

// waitFor 轮询到表达式为真；整页导航期间执行上下文会被销毁，那种错误当成「还没好」。
async function waitFor(cdp: CDP, expression: string, label: string, timeoutMs = 20_000): Promise<unknown> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    try {
      const v = await cdp.eval<unknown>(expression);
      if (v) return v;
    } catch {
      // 导航中
    }
    if (Date.now() > deadline) throw new Error(`等不到：${label}`);
    await sleep(200);
  }
}

function assert(cond: unknown, what: string): asserts cond {
  if (!cond) throw new Error(`断言失败：${what}`);
}

// ─── 起进程、找页面 ──────────────────────────────────────────────────────────

// window 形态自己起桌面壳；attach 形态由调用方起好浏览器，这里只附加。
let child: ChildProcess | undefined;
if (mode === "window") {
  child = spawn(target, ["ui"], {
    // 调试口走 lumen 自己的开关（Wails 的纯 Go 加载器会清空 WebView2 那个环境变量）。
    env: { ...process.env, LUMEN_UI_DEBUG_PORT: String(CDP_PORT) },
    stdio: "ignore",
    detached: true,
    windowsHide: true, // 不挂控制台窗口；桌面窗口是程序自己 Show 出来的，不受影响
  });
}
// 收尾必须同步、且不能放进进程退出钩子——那里再 spawn 的子进程跑不完，结果是壳
// 留在那儿、脚本也不返回（踩过）。
const killTree = () => {
  if (child?.pid) spawnSync("taskkill", ["/PID", String(child.pid), "/T", "/F"], { stdio: "ignore" });
};
// 看门狗：驱动真实窗口 / 浏览器的脚本不许有挂死不返回的可能。
setTimeout(() => {
  console.error(`e2e 超时（${WATCHDOG_MS / 1000} 秒）`);
  killTree();
  process.exit(3);
}, WATCHDOG_MS).unref?.();

async function findPage(): Promise<{ webSocketDebuggerUrl: string; url: string }> {
  const deadline = Date.now() + 40_000;
  for (;;) {
    try {
      const list = (await (await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`)).json()) as {
        type: string;
        url: string;
        webSocketDebuggerUrl: string;
      }[];
      const page = list.find((t) => t.type === "page" && /^http:\/\/lumen-[0-9a-f]+\.localhost:\d+\//.test(t.url));
      if (page) return page;
    } catch {
      // 远程调试口还没开
    }
    if (Date.now() > deadline) throw new Error(`40 秒内没在调试口 ${CDP_PORT} 上找到壳的页面（远程调试口没开？入口 URL 没打开？）`);
    await sleep(300);
  }
}

// ─── 步骤 ───────────────────────────────────────────────────────────────────

const READY = `document.readyState === "complete" && (document.getElementById("root")?.children.length ?? 0) > 0`;

async function step(name: string, fn: () => Promise<void>, cdp: CDP): Promise<void> {
  try {
    await fn();
    console.log(`PASS ${name}`);
  } catch (e) {
    await cdp.shot(`FAIL-${name}`).catch(() => {});
    throw e;
  }
}

async function main(): Promise<void> {
  const page = await findPage();
  console.log(`窗口页面：${page.url}`);
  const cdp = await CDP.connect(page.webSocketDebuggerUrl);
  await cdp.send("Runtime.enable");
  await cdp.send("Page.enable");

  // 1) 登录页：未登录 → 任何页面都会被带到这里；壳里多一栏服务器地址。
  await step("登录页", async () => {
    await waitFor(cdp, `${READY} && location.pathname === "/login" && !!document.querySelector('label[for="server"]')`, "登录页");
    await cdp.eval(HELPERS);
    const s = await cdp.eval<{ shell: string; host: string; hasServer: boolean; footer: string; path: string }>(`({
      shell: document.documentElement.dataset.lumenShell ?? "",
      host: document.documentElement.dataset.lumenHost ?? "",
      hasServer: !!document.querySelector('label[for="server"]'),
      footer: document.querySelector("p.text-center")?.textContent ?? "",
      path: location.pathname + location.search,
    })`);
    assert(s.shell === "1", `页面应带壳标记，得到 ${JSON.stringify(s)}`);
    assert(s.host === "", `未登录时 data-lumen-host 应为空，得到 ${JSON.stringify(s)}`);
    assert(s.hasServer, "壳里的登录页应有「服务器地址」一栏");
    assert(s.footer === "桌面客户端", `壳里页脚不该显示随机主机名，得到 ${s.footer}`);
    assert(s.path.startsWith("/login?next="), `应是从业务页被带到登录页，得到 ${s.path}`);
    await cdp.shot("01-login");
  }, cdp);

  // 2) 密码错了：说人话，不泄露细节；仍停在登录页。
  await step("登录失败口径", async () => {
    const filled = await cdp.eval<boolean>(`(() => {
      const s = document.getElementById("server");
      const u = document.getElementById("username");
      const p = document.getElementById("password");
      if (!s || !u || !p) return false;
      window.__e2e.setInput(s, ${JSON.stringify(server)});
      window.__e2e.setInput(u, ${JSON.stringify(username)});
      window.__e2e.setInput(p, "definitely-wrong");
      // 提交前再读一遍：地址必须是测试服务器——绝不能把密码发往内置默认地址。
      return s.value === ${JSON.stringify(server)} && u.value === ${JSON.stringify(username)};
    })()`);
    assert(filled, "登录表单没填上");
    await cdp.eval(`document.querySelector("form").requestSubmit()`);
    await waitFor(cdp, `document.body.innerText.includes("用户名或密码错误")`, "「用户名或密码错误」");
    assert((await cdp.eval<string>(`location.pathname`)) === "/login", "失败后应停在登录页");
    await cdp.shot("02-login-wrong-password");
  }, cdp);

  // 3) 壳内登录：= lumen login。登录后进业务页，顶栏有「本机」与「退出」。
  await step("壳内登录", async () => {
    const filled = await cdp.eval<boolean>(`(() => {
      const s = document.getElementById("server");
      const p = document.getElementById("password");
      if (!s || !p) return false;
      window.__e2e.setInput(p, ${JSON.stringify(password)});
      return s.value === ${JSON.stringify(server)};
    })()`);
    assert(filled, "服务器地址变了或表单没了");
    await cdp.eval(`document.querySelector("form").requestSubmit()`);
    // 「退出」按钮要等登录态查询回来才渲染：等到它在，再读顶栏。
    await waitFor(
      cdp,
      `${READY} && location.pathname === "/" && !document.body.innerText.includes("加载中") && Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "退出")`,
      "登录后的会话页加载完",
    );
    await cdp.eval(HELPERS);
    const s = await cdp.eval<{ logout: string; local: boolean; me: number; cookie: string }>(`(async () => ({
      logout: Array.from(document.querySelectorAll("button")).find((b) => b.textContent.trim() === "退出")?.title ?? "",
      local: Array.from(document.querySelectorAll("a")).some((a) => a.textContent.trim() === "本机"),
      me: await window.__e2e.api("/api/me"),
      cookie: document.cookie,
    }))()`);
    assert(s.me === 200, `/api/me 经代理应 200，得到 ${s.me}`);
    assert(s.logout.includes(username), `退出按钮应带用户名，得到 ${JSON.stringify(s.logout)}`);
    assert(s.local, "顶栏应有「本机」入口");
    assert(!s.cookie.includes("lumen_ui"), "界面凭据是 HttpOnly Cookie，脚本读不到才对");
    await cdp.shot("03-sessions");
  }, cdp);

  // 4) 会话详情：经代理的大响应在 WebView2 里完整渲染。
  await step("会话详情", async () => {
    const id = await cdp.eval<string>(`fetch("/api/transcripts", { credentials: "include" })
      .then((r) => r.json()).then((d) => d.transcripts?.[0]?.id ?? "")`);
    assert(id, "会话列表是空的（冒烟脚本应先预置一条）");
    await cdp.eval(`location.assign(${JSON.stringify("/t/" + id)})`);
    // 等数据真回来（「加载中…」消失），而不是只等文档就绪。
    await waitFor(
      cdp,
      `${READY} && location.pathname === ${JSON.stringify("/t/" + id)} && !document.body.innerText.includes("加载中")`,
      "会话详情页加载完",
    );
    await cdp.eval(HELPERS);
    const text = await cdp.eval<string>(`document.body.innerText`);
    assert(!/加载失败|会话已失效|shell_session_expired/.test(text), `详情页报错：${text.slice(0, 200)}`);
    assert(text.length > 200, `详情页内容太少（${text.length} 字）`);
    await cdp.shot("04-detail");
  }, cdp);

  // 5)「本机」页：状态总览 / 团队仓库对账 / hook 采集三块都在，读的是这台设备。
  // 详情页没有顶栏（只有「返回列表」），先回列表页再点顶栏的「本机」。
  await step("本机页", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("a", "← 返回列表")`), "点不到「返回列表」");
    await waitFor(cdp, `${READY} && location.pathname === "/" && !document.body.innerText.includes("加载中")`, "回到会话列表");
    await cdp.eval(HELPERS);
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("a", "本机")`), "点不到「本机」");
    // 三块的标题先出来，里面的内容各自异步到齐：等用户名 / 服务器 / watcher /
    // 对账状态 / hook 列表都渲染出来再断言——等到标题就读会偶发扑空。
    await waitFor(
      cdp,
      `location.pathname === "/local" && !document.body.innerText.includes("加载中") && document.body.innerText.includes("状态总览") && document.body.innerText.includes("团队仓库对账") && document.body.innerText.includes("hook 采集") && document.body.innerText.includes(${JSON.stringify(username)}) && document.body.innerText.includes(${JSON.stringify(server)}) && document.body.innerText.includes("watcher 运行中") && document.body.innerText.includes("未配置") && document.querySelectorAll("li").length >= 20`,
      "本机页三块内容到齐",
    );
    const s = await cdp.eval<{ text: string; rows: number; localApi: string }>(`(async () => ({
      text: document.body.innerText,
      rows: document.querySelectorAll("li").length,
      localApi: await (await fetch("/api/status", { credentials: "include" })).text(),
    }))()`);
    assert(s.text.includes(username), `状态总览应显示已登录用户 ${username}`);
    assert(s.text.includes(server), "状态总览应显示服务器地址");
    assert(s.text.includes("watcher 运行中"), "登录后应自动拉起后台采集");
    assert(s.text.includes("未配置"), "团队仓库未配置");
    assert(s.rows >= 20, `hook 列表行数 ${s.rows}（描述表有 25 个工具）`);
    assert(s.localApi.includes('"loggedIn":true'), "/api/status 应报已登录");
    await cdp.shot("05-local");
  }, cdp);

  // 6) 两步确认退出：= lumen logout。第一下只是变红，第二下才真的退出。
  await step("退出登录", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "退出")`), "点不到「退出」");
    await waitFor(cdp, `Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "确认退出？")`, "退出按钮进入确认态");
    assert((await cdp.eval<string>(`location.pathname`)) === "/local", "第一下不该真的退出");
    assert((await cdp.eval<number>(`window.__e2e.api("/api/me")`)) === 200, "第一下之后应仍是登录态");
    await cdp.shot("06-logout-armed");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "确认退出？")`), "点不到「确认退出？」");
    await waitFor(cdp, `${READY} && location.pathname === "/login" && !!document.querySelector('label[for="server"]')`, "退出后的登录页");
    await cdp.eval(HELPERS);
    const s = await cdp.eval<{ me: number; server: string }>(`(async () => ({
      me: await window.__e2e.api("/api/me"),
      server: document.getElementById("server")?.value ?? "",
    }))()`);
    assert(s.me === 401, `退出后 /api/me 应 401，得到 ${s.me}`);
    assert(s.server === server, `退出后登录页应预填刚用过的服务器地址，得到 ${JSON.stringify(s.server)}`);
    await cdp.shot("07-after-logout");
  }, cdp);

  // 7) 整个过程页面里不许有未捕获异常。
  await step("页面无未捕获异常", async () => {
    assert(cdp.exceptions.length === 0, `页面异常：\n${cdp.exceptions.join("\n")}`);
  }, cdp);

  console.log(`截图：${shots}`);
}

let code = 0;
try {
  await main();
  console.log("ok");
} catch (e) {
  console.error(String(e));
  code = 1;
} finally {
  killTree();
}
// 显式退出：到调试口的 WebSocket 还开着，不退出进程会一直挂着。
process.exit(code);
