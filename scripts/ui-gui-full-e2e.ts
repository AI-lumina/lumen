#!/usr/bin/env bun
// 桌面 GUI 全业务端到端（桌面壳设计 2026-12-05）：驱动**真实的 Wails 桌面窗口**，
// 用界面把 lumen 的业务功能走一遍。每一步截图到 <workdir>/shots/gui/，文件系统类
// 的断言（junction、hook 配置）在 Node 侧做。
//
// 用法：bun ui-gui-full-e2e.ts <lumen-wails.exe> <服务器> <管理员> <管理员密码>
// <成员> <成员密码> <工作目录（Windows 形态）>
// 由 scripts/ui-gui-full-smoke.sh 调用：那边起好隔离的服务端 + 后台采集（admin
// 身份，会话/设备/清单都有数据），并把隔离环境放进本进程的环境变量；窗口调试口
// 走 LUMEN_UI_DEBUG_PORT。退出码 0 = 通过。

import { spawn, spawnSync, type ChildProcess } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const [exe, server, adminUser, adminPass, memberUser, memberPass, work] = process.argv.slice(2);
if (!exe || !server || !adminUser || !adminPass || !memberUser || !memberPass || !work) {
  console.error(
    "用法：bun ui-gui-full-e2e.ts <lumen-wails.exe> <服务器> <管理员> <管理员密码> <成员> <成员密码> <工作目录>",
  );
  process.exit(2);
}
const CDP_PORT = Number(process.env.UI_CDP_PORT ?? 9383);
const HOME = join(work, "home");
const shots = join(work, "shots", "gui");
mkdirSync(shots, { recursive: true });
const WATCHDOG_MS = Number(process.env.UI_E2E_TIMEOUT_MS ?? 240_000);

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

// ─── CDP（Chromium 远程调试协议的最小封装）────────────────────────────────────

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
    })) as { result: { value?: T }; exceptionDetails?: { text: string } };
    if (res.exceptionDetails) throw new Error(`页面里执行出错：${res.exceptionDetails.text}`);
    return res.result.value as T;
  }

  async shot(name: string): Promise<void> {
    const res = (await this.send("Page.captureScreenshot", { format: "png" })) as { data: string };
    writeFileSync(join(shots, `${name}.png`), Buffer.from(res.data, "base64"));
  }
}

// 页面里的辅助函数（每次整页导航后重新注入）。clickContaining 找「文本包含 needle
// 的最深元素」点它——卡片 / 行这类容器直接按整段文本匹配不到。
const HELPERS = `
window.__e2e = {
  setInput(el, value) {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  },
  setTextarea(el, value) {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value').set.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  },
  pressEnter(el) {
    el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
  },
  api: (path, init) => fetch(path, { credentials: 'include', ...init }).then((r) => r.status),
  clickText: (tag, text) => {
    const el = Array.from(document.querySelectorAll(tag)).find((n) => n.textContent.trim() === text);
    if (!el) return false;
    el.click();
    return true;
  },
  clickContaining: (tag, needle) => {
    const all = Array.from(document.querySelectorAll(tag)).filter((n) => n.textContent.includes(needle));
    if (!all.length) return false;
    all.sort((a, b) => a.querySelectorAll('*').length - b.querySelectorAll('*').length);
    all[0].click();
    return true;
  },
  clickWithin: (needle, buttonText) => {
    const all = Array.from(document.querySelectorAll('div,section,li,tr')).filter((n) => n.textContent.includes(needle));
    all.sort((a, b) => a.querySelectorAll('*').length - b.querySelectorAll('*').length);
    for (const box of all) {
      const btn = Array.from(box.querySelectorAll('button')).find((b) => b.textContent.trim() === buttonText);
      if (btn) { btn.click(); return true; }
    }
    return false;
  },
  navLink: (text) => {
    const a = Array.from(document.querySelectorAll('nav a,nav button')).find((n) => n.textContent.trim() === text);
    if (!a) return false;
    a.click();
    return true;
  },
  uploadToInput: (selector, name, content) => {
    const input = document.querySelector(selector);
    if (!input) return false;
    const dt = new DataTransfer();
    dt.items.add(new File([content], name, { type: 'text/plain' }));
    input.files = dt.files;
    input.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  },
  aclCheckMemberRow: (username) => {
    const row = Array.from(document.querySelectorAll('tbody tr')).find((r) => r.textContent.includes(username));
    if (!row) return false;
    const boxes = Array.from(row.querySelectorAll('input[type=checkbox]'));
    if (boxes.length < 2) return false;
    boxes[boxes.length - 1].click();
    return true;
  },
  fileExists: (p) => { try { return require('fs').existsSync(p); } catch { return false; } },
};`;

// ─── 驱动用的基础件 ──────────────────────────────────────────────────────────

const READY = `document.readyState === "complete" && (document.getElementById("root")?.children.length ?? 0) > 0`;

function assert(cond: unknown, what: string): asserts cond {
  if (!cond) throw new Error(`断言失败：${what}`);
}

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
    await sleep(250);
  }
}

async function injectHelpers(cdp: CDP): Promise<void> {
  await cdp.eval(HELPERS);
}

async function step(name: string, fn: () => Promise<void>, cdp: CDP): Promise<void> {
  try {
    await fn();
    console.log(`PASS ${name}`);
  } catch (e) {
    await cdp.shot(`FAIL-${name}`).catch(() => {});
    throw e;
  }
}

async function findPage(): Promise<{ webSocketDebuggerUrl: string }> {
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
      // 调试口还没开
    }
    if (Date.now() > deadline) throw new Error("40 秒内没找到桌面窗口的页面");
    await sleep(300);
  }
}

// Node 侧：按命令行精确停掉这个环境里的后台采集（e2e 后段注销前必须停），并等
// 进程真的消失。匹配在 Node 里做：冒烟传进来的 work 是 cygpath -m 的正斜杠形态，
// 而 WMI 的 CommandLine 是反斜杠——powershell 里 Contains 永远对不上（2026-12-06
// 踩过：count 恒 0 是「匹配到 0 个」，不是「杀干净了」）。
const WORK_WIN = work.replace(/\//g, "\\").toLowerCase();

function watcherPids(): string[] {
  const q = spawnSync("powershell", [
    "-NoProfile", "-Command",
    // PowerShell 的 -f 不解释 \t：输出的是字面的反斜杠+t，下面按这两个字符切分。
    `Get-CimInstance Win32_Process -Filter "Name='lumen.exe'" | ForEach-Object { '{0}\\t{1}' -f $_.ProcessId, $_.CommandLine }`,
  ], { encoding: "utf8" });
  return (q.stdout ?? "")
    .split("\n")
    .map((line) => {
      const [pid, ...rest] = line.split("\\t");
      const cmd = (rest.join("\\t") ?? "").replace(/\//g, "\\").toLowerCase();
      return cmd.includes(WORK_WIN) && cmd.includes(" watch") ? pid.trim() : "";
    })
    .filter(Boolean);
}

function killWatchers(): void {
  for (let i = 0; i < 10; i++) {
    const pids = watcherPids();
    if (pids.length === 0) return;
    for (const pid of pids) {
      spawnSync("powershell", ["-NoProfile", "-Command", `Stop-Process -Id ${pid} -Force -ErrorAction SilentlyContinue`], { stdio: "ignore" });
    }
    sleep(500);
  }
  const left = watcherPids();
  if (left.length) throw new Error(`停不掉后台采集：${left.join(",")}`);
}

// ─── 窗口进程 ────────────────────────────────────────────────────────────────

let child: ChildProcess | undefined;
if (process.argv[2] === "window") {
  // 参数[0] 是 bun 与脚本自己；这里 exe 已经是 argv[2]。
}
child = spawn(exe, ["ui"], {
  env: { ...process.env, LUMEN_UI_DEBUG_PORT: String(CDP_PORT) },
  stdio: "ignore",
  detached: true,
  windowsHide: true,
});
const killTree = () => {
  if (child?.pid) spawnSync("taskkill", ["/PID", String(child.pid), "/T", "/F"], { stdio: "ignore" });
};
setTimeout(() => {
  console.error(`e2e 超时（${WATCHDOG_MS / 1000} 秒）`);
  killTree();
  process.exit(3);
}, WATCHDOG_MS).unref?.();

// ─── 走查 ────────────────────────────────────────────────────────────────────

let code = 0;
try {
  const page = await findPage();
  console.log(`窗口页面：${page.url.replace(/\?token=[0-9a-f]+/, "?token=…")}`);
  const cdp = await CDP.connect(page.webSocketDebuggerUrl);
  await cdp.send("Runtime.enable");
  await cdp.send("Page.enable");

  // 1) 免登录直入：设备优先下未登录也直接进客户端，页面带壳标记与配置的目标地址，
  // 右上角有「登录」。地址来自本机配置（server.json），在弹窗里再核对一遍。
  await step("免登录直入", async () => {
    await waitFor(cdp, `${READY} && location.pathname === "/" && !document.body.innerText.includes("加载中")`, "未登录直入的会话页");
    await injectHelpers(cdp);
    const s = await cdp.eval<{ shell: string; hostAttr: string; loginBtn: boolean }>(`({
      shell: document.documentElement.dataset.lumenShell ?? "",
      hostAttr: document.documentElement.dataset.lumenHost ?? "",
      loginBtn: Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "登录"),
    })`);
    assert(s.shell === "1", `壳标记 ${JSON.stringify(s)}`);
    assert(s.hostAttr === server, `未登录也应显示配置的目标地址，得到 ${JSON.stringify(s.hostAttr)}`);
    assert(s.loginBtn, "未登录的顶栏应有「登录」按钮");
    await cdp.shot("01-device-first");
  }, cdp);

  // 2) 登录失败口径（弹窗；先核对弹窗里显示的服务器就是测试服务端，绝不把密码
  // 发到别的地址）。
  await step("登录失败口径（弹窗）", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "登录")`), "点不到右上角「登录」");
    await waitFor(cdp, `!!document.querySelector('[aria-labelledby="login-modal-title"]')`, "登录弹窗出现");
    await waitFor(cdp, `document.body.innerText.includes(${JSON.stringify(server)})`, "弹窗里应显示测试服务器地址");
    const ok = await cdp.eval<boolean>(`(() => {
      const u = document.getElementById("modal-username");
      const p = document.getElementById("modal-password");
      if (!u || !p) return false;
      window.__e2e.setInput(u, ${JSON.stringify(adminUser)});
      window.__e2e.setInput(p, "wrong-pass");
      return u.value === ${JSON.stringify(adminUser)};
    })()`);
    assert(ok, "弹窗表单没填上");
    await cdp.eval(`document.querySelector('[aria-labelledby="login-modal-title"] form').requestSubmit()`);
    await waitFor(cdp, `document.body.innerText.includes("用户名或密码错误")`, "错误提示");
    assert((await cdp.eval<string>(`location.pathname`)) === "/", "失败后应留在会话页");
    await cdp.shot("02-login-wrong");
  }, cdp);

  // 3) 壳内登录（管理员，弹窗还在）。
  await step("壳内登录", async () => {
    await cdp.eval(`window.__e2e.setInput(document.getElementById("modal-password"), ${JSON.stringify(adminPass)});
      document.querySelector('[aria-labelledby="login-modal-title"] form').requestSubmit(); true`);
    // 登录要等网络往返（密码换 token → 绑定设备 → 认领会话）：先等弹窗关闭（成功
    // 才关；失败会停在错误上，后面的断言会让它现形），再等页面回 Read。
    await waitFor(cdp, `!document.querySelector('[aria-labelledby="login-modal-title"]')`, "登录弹窗关闭（登录完成）", 30_000);
    await waitFor(cdp, `${READY} && location.pathname === "/" && !document.body.innerText.includes("加载中")`, "会话页");
    await injectHelpers(cdp);
    const s = await cdp.eval<{ me: number; admin: boolean }>(`(async () => ({
      me: await window.__e2e.api("/api/me"),
      admin: !!Array.from(document.querySelectorAll("a")).find((a) => a.textContent.trim() === "管理"),
    }))()`);
    assert(s.me === 200, `/api/me ${s.me}`);
    assert(s.admin, "管理员应看到「管理」入口");
    await cdp.shot("03-sessions");
  }, cdp);

  // 4) 会话列表：采集上来的会话在，筛选控件在，搜索框能用。
  await step("会话列表与筛选", async () => {
    await waitFor(cdp, `document.body.innerText.includes("gpt-5.2-codex")`, "会话出现");
    assert(await cdp.eval<boolean>(`!!document.querySelector("select")`), "应有仓库筛选");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "团队")`), "个人/团队切换应存在");
    const before = await cdp.eval<boolean>(`document.body.innerText.includes("github.com/team/repo")`);
    assert(before, "会话应显示仓库");
    await cdp.shot("04-list");
  }, cdp);

  // 5) 会话详情：点第一行进详情，消息流渲染。
  await step("会话详情", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickContaining("a", "gpt-5.2-codex")`), "点不到会话行");
    await waitFor(cdp, `${READY} && location.pathname.startsWith("/t/") && document.body.innerText.length > 400`, "详情页");
    // commits 侧栏是异步渲染的（懒挂载）：等它出来再读，不能拿到文本就断言。
    await waitFor(cdp, `document.body.innerText.includes("COMMIT")`, "commits 侧栏");
    await injectHelpers(cdp);
    const s = await cdp.eval<{ text: string }>(`({
      text: document.body.innerText,
    })`);
    assert(!s.text.includes("加载失败"), "详情页报错");
    assert(s.text.includes("JOKE.md") || s.text.length > 400, `详情内容太少（${s.text.length} 字）`);
    assert(s.text.includes("COMMIT"), "应有 commits 侧栏");
    await cdp.shot("05-detail");
  }, cdp);

  // 6) 项目：新建 → 卡片 → 打开看板（详情页没有顶栏，先整页导航回去）。
  await step("新建项目", async () => {
    await cdp.eval(`location.assign("/projects"); true`);
    await waitFor(cdp, `${READY} && location.pathname === "/projects" && !document.body.innerText.includes("加载中")`, "项目列表");
    await injectHelpers(cdp);
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "+ 新建项目")`), "点不到新建项目");
    await waitFor(cdp, `document.body.innerText.includes("名称（必填）")`, "新建弹层");
    await cdp.eval(`(() => {
      const form = Array.from(document.querySelectorAll("form")).find((f) => f.textContent.includes("名称（必填）"));
      const input = form.querySelector("input");
      window.__e2e.setInput(input, "GUI 冒烟项目");
      const tas = form.querySelectorAll("textarea");
      window.__e2e.setTextarea(tas[0], "从桌面窗口建的项目");
      window.__e2e.setTextarea(tas[1], "跑通桌面 GUI 的全部业务");
      return true;
    })()`);
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "创建")`), "点不到创建");
    await waitFor(cdp, `document.body.innerText.includes("GUI 冒烟项目")`, "项目卡片");
    assert(await cdp.eval<boolean>(`window.__e2e.clickContaining("div", "GUI 冒烟项目")`), "点不到项目卡片");
    await waitFor(cdp, `location.pathname.startsWith("/projects/")`, "项目详情");
    // 项目页默认直接打开「任务」看板。
    await waitFor(cdp, `document.body.innerText.includes("待开始")`, "看板");
    await cdp.shot("06-project-board");
  }, cdp);

  // 7) 项目配置：关联仓库 + 添加成员。
  await step("项目配置（仓库与成员）", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "配置")`), "点不到配置 tab");
    await waitFor(cdp, `document.body.innerText.includes("仓库（")`, "配置页");
    const repoOk = await cdp.eval<boolean>(`(() => {
      const input = document.querySelector('input[placeholder^="https://github.com"]');
      if (!input) return false;
      window.__e2e.setInput(input, "github.com/team/repo");
      return true;
    })()`);
    assert(repoOk, "找不到仓库输入框");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "关联")`), "点不到关联");
    await waitFor(cdp, `document.body.innerText.includes("github.com/team/repo")`, "仓库已关联");
    const memOk = await cdp.eval<boolean>(`(() => {
      const input = document.querySelector('input[placeholder="用户名"]');
      if (!input) return false;
      window.__e2e.setInput(input, ${JSON.stringify(memberUser)});
      return true;
    })()`);
    assert(memOk, "找不到成员输入框");
    assert(await cdp.eval<boolean>(`window.__e2e.clickWithin("成员（", "添加")`), "点不到添加成员");
    await waitFor(cdp, `document.body.innerText.includes("成员（2）")`, "成员已加");
    await cdp.shot("07-project-config");
  }, cdp);

  // 8) 任务看板：列「+」快建任务 → 打开抽屉 → 评论 + 附件上传。
  await step("看板建任务与抽屉", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "任务")`), "点不到任务 tab");
    await waitFor(cdp, `document.body.innerText.includes("待开始")`, "看板");
    assert(
      await cdp.eval<boolean>(`(() => {
        const b = document.querySelector('button[title="在此列新建任务"]');
        if (!b) return false; b.click(); return true;
      })()`),
      "点不到列「+」",
    );
    await waitFor(cdp, `!!document.querySelector('input[placeholder="标题，回车创建"]')`, "快建输入框");
    await cdp.eval(`(() => {
      const input = document.querySelector('input[placeholder="标题，回车创建"]');
      window.__e2e.setInput(input, "GUI 建的任务");
      window.__e2e.pressEnter(input);
      return true;
    })()`);
    await waitFor(cdp, `document.body.innerText.includes("GUI 建的任务")`, "任务卡片");
    assert(await cdp.eval<boolean>(`window.__e2e.clickContaining("div", "GUI 建的任务")`), "点不到任务卡片");
    await waitFor(cdp, `document.body.innerText.includes("附件（")`, "任务抽屉");
    // 评论（单行 input 在 form onSubmit 里：合成 Enter 不触发隐式提交，用 requestSubmit）
    await waitFor(cdp, `!!document.querySelector('input[placeholder^="添加评论"]')`, "评论框");
    await cdp.eval(`(() => {
      const input = document.querySelector('input[placeholder^="添加评论"]');
      window.__e2e.setInput(input, "GUI 发的评论");
      input.closest("form").requestSubmit();
      return true;
    })()`);
    await waitFor(cdp, `document.body.innerText.includes("GUI 发的评论")`, "评论出现");
    // 附件（DataTransfer 构造文件，走真实的上传管线与服务端安全闸门）
    const up = await cdp.eval<boolean>(`window.__e2e.uploadToInput('input[type=file]', "notes.txt", "clean notes\\nsecond line")`);
    assert(up, "找不到附件 input[type=file]");
    await waitFor(cdp, `document.body.innerText.includes("notes.txt")`, "附件出现");
    await cdp.shot("08-task-drawer");
    // 跳到详情页（抽屉顶部的「在详情页打开」链接）
    assert(await cdp.eval<boolean>(`(() => { const a = document.querySelector('a[title="在详情页打开"]'); if (!a) return false; a.click(); return true; })()`), "点不到详情页链接");
    await waitFor(cdp, `${READY} && location.pathname.startsWith("/tasks/") && document.body.innerText.includes("T-1")`, "任务详情页");
    await injectHelpers(cdp);
  }, cdp);

  // 9) 任务详情页：状态流转 + 简报预览。
  await step("任务状态与简报", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "进行中")`), "点不到「进行中」");
    await waitFor(cdp, `(() => { const b = Array.from(document.querySelectorAll("button")).find((x) => x.textContent.trim() === "进行中"); return b && b.className.includes("emerald"); })()`, "状态翻正");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "展开预览")`), "点不到展开预览");
    await waitFor(cdp, `document.body.innerText.includes("项目：GUI 冒烟项目")`, "简报渲染");
    // 会话挂到任务上改为手工关联：简报首行是任务号加标题，不再带任务标记。
    const brief = await cdp.eval<string>(`document.body.innerText`);
    assert(brief.includes("T-1 GUI 建的任务"), "简报首行应是任务号加标题");
    assert(!brief.includes("lumen-task"), "简报不应再带任务标记");
    await cdp.shot("09-task-detail");
  }, cdp);

  // 9b) 项目「会话」页：关联文件夹 → 会话归属项目 → 关联任务 → 任务页出现关联会话。
  await step("项目会话（关联文件夹与关联任务）", async () => {
    // 详情页没有顶栏：点面包屑回项目。
    assert(
      await cdp.eval<boolean>(`window.__e2e.clickContaining("a", "GUI 冒烟项目")`),
      "点不到面包屑里的项目",
    );
    await waitFor(
      cdp,
      `${READY} && location.pathname.startsWith("/projects/") && !document.body.innerText.includes("加载中")`,
      "项目页",
    );
    await injectHelpers(cdp);
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "会话")`), "点不到会话 tab");
    await waitFor(cdp, `document.body.innerText.includes("关联文件夹（0）")`, "会话页");
    assert(
      await cdp.eval<boolean>(`window.__e2e.clickText("button", "＋ 关联文件夹")`),
      "点不到关联文件夹",
    );
    await waitFor(
      cdp,
      `!!Array.from(document.querySelectorAll("button")).find((b) => b.textContent.trim() === "关联")`,
      "目录候选",
    );
    await cdp.shot("09b-folder-picker");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "关联")`), "点不到关联按钮");
    await waitFor(cdp, `document.body.innerText.includes("关联文件夹（1）")`, "文件夹已关联");
    // 关联之后，这个目录下上传的会话归属项目：出现在下面的项目会话里。
    await waitFor(cdp, `document.body.innerText.includes("gpt-5.2-codex")`, "项目会话出现");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "关联任务")`), "点不到关联任务");
    await waitFor(cdp, `document.body.innerText.includes("可关联的任务")`, "关联任务弹层");
    const checked = await cdp.eval<boolean>(`(() => {
      const label = Array.from(document.querySelectorAll("label")).find((l) => l.textContent.includes("GUI 建的任务"));
      if (!label) return false;
      const box = label.querySelector('input[type=checkbox]');
      if (!box) return false;
      box.click();
      return true;
    })()`);
    assert(checked, "点不到任务的勾选框");
    // 勾选即时生效：弹层里出现「已关联」，行上出现「已挂」的任务徽标。
    await waitFor(cdp, `document.body.innerText.includes("已挂")`, "行上出现已挂的任务");
    await cdp.shot("09b-link-task");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "完成")`), "点不到完成");
    assert(
      await cdp.eval<boolean>(`(() => {
        const a = Array.from(document.querySelectorAll('a')).find((x) => x.getAttribute("href") === "/tasks/T-1");
        if (!a) return false;
        a.click();
        return true;
      })()`),
      "点不到行上的任务徽标",
    );
    await waitFor(
      cdp,
      `${READY} && location.pathname === "/tasks/T-1" && document.body.innerText.includes("关联会话（1）")`,
      "任务页的关联会话",
    );
    await cdp.shot("09b-task-with-session");
  }, cdp);

  // 9c) 统计页（AI 使用观察）：天数切换、成员表下钻、任务筛选页签。
  await step("统计页（成员表、下钻与任务筛选）", async () => {
    // 任务页没有顶栏：整页导航到统计页。
    await cdp.eval(`location.assign("/stats"); true`);
    await waitFor(
      cdp,
      `${READY} && location.pathname === "/stats" && document.body.innerText.includes("活跃天数")`,
      "统计页",
    );
    await injectHelpers(cdp);
    // 站点管理员默认进「全站」。GUI 冒烟的种子会话是夹具的旧时间戳（不在窗口内），
    // 所以这里只断言结构与交互，不断言具体数字。
    assert(
      await cdp.eval<boolean>(`/近 30 天活跃成员 \\d+ 人，共 \\d+ 人/.test(document.body.innerText)`),
      "趋势标题应是全站范围",
    );
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "7 天")`), "点不到 7 天");
    await waitFor(
      cdp,
      `location.search.includes("days=7") && /近 7 天活跃成员 \\d+ 人/.test(document.body.innerText)`,
      "天数写进网址",
    );
    // 点第一行的「创建」列（第九列、按钮索引 7）：管理员当天建过任务，表格下方展开它创建的任务。
    assert(
      await cdp.eval<boolean>(`(() => {
        const row = document.querySelector("tbody tr");
        if (!row) return false;
        const buttons = row.querySelectorAll("button");
        if (buttons.length < 9) return false;
        buttons[7].click();
        return true;
      })()`),
      "点不到成员行的创建数",
    );
    await waitFor(
      cdp,
      `document.body.innerText.includes("窗口内创建的任务") && document.querySelectorAll('a[href^="/tasks/"]').length >= 1`,
      "下钻明细",
    );
    await cdp.shot("09c-stats-drilldown");
    assert(
      await cdp.eval<boolean>(`window.__e2e.clickText("button", "完成后又开了会话")`),
      "点不到任务筛选",
    );
    await waitFor(cdp, `document.body.innerText.includes("这是返工的线索")`, "线索说明");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "进行中很久")`), "点不到进行中很久");
    await waitFor(cdp, `document.body.innerText.includes("14 天没动")`, "停滞天数选项");
    // 切到项目范围：下拉的值是 project:<id>；用原生 setter 改值再派发 change（React 只认这一种）。
    // 没关联目录的成员在名字旁标出来。
    assert(
      await cdp.eval<boolean>(`(() => {
        const s = document.querySelector('select[aria-label="范围"]');
        if (!s) return false;
        const opt = Array.from(s.options).find((o) => o.textContent.startsWith("项目："));
        if (!opt) return false;
        Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value").set.call(s, opt.value);
        s.dispatchEvent(new Event("change", { bubbles: true }));
        return true;
      })()`),
      "点不到项目范围",
    );
    await waitFor(
      cdp,
      `location.search.includes("scope=project") && document.body.innerText.includes("未关联目录")`,
      "项目范围",
    );
    await cdp.shot("09c-stats");
  }, cdp);

  // 10) 共享库：我的（清单 + 开启分享）→ 草稿 → 发布 → 共享 → 设备。
  await step("共享库（发布流）", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.navLink("共享")`), "点不到「共享」");
    await waitFor(cdp, `location.pathname === "/shares" && document.body.innerText.includes("greet")`, "我的清单");
    assert(await cdp.eval<boolean>(`document.body.innerText.includes("codex-only")`), "清单里应有 codex-only");
    assert(await cdp.eval<boolean>(`window.__e2e.clickWithin("greet", "开启分享")`), "点不到 greet 的开启分享");
    // 设备 60s 一轮取指令；页面自己每 8s 轮询草稿，这里轮到「发布」按钮出现为止。
    await waitFor(
      cdp,
      `(() => { const b = Array.from(document.querySelectorAll("button")).find((x) => x.textContent.trim() === "发布"); return !!b; })()`,
      "草稿就绪（发布按钮）",
      150_000,
    );
    await cdp.shot("10-draft");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "发布")`), "点不到发布");
    await waitFor(cdp, `document.body.innerText.includes("v1")`, "已发布（v1）");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "共享")`), "点不到共享 tab");
    await waitFor(cdp, `document.body.innerText.includes("@Admin")`, "共享里看到 @Admin 的分享");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "设备")`), "点不到设备 tab");
    await waitFor(cdp, `document.body.innerText.includes("在线") || document.body.innerText.includes("离线")`, "设备页");
    await cdp.shot("10-shares");
  }, cdp);

  // 11) 本机页：状态总览（watcher 在跑）→ 对账装/卸（文件断言）→ hook 装/卸（文件断言）。
  await step("本机页（对账与 hook）", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.navLink("本机")`), "点不到「本机」");
    await waitFor(cdp, `location.pathname === "/local" && document.body.innerText.includes("状态总览")`, "本机页");
    await waitFor(cdp, `document.body.innerText.includes("watcher 运行中")`, "状态总览显示采集运行中");
    // 对账：保存并立即对账（本地 bare origin）
    await cdp.eval(`(() => {
      window.__e2e.setInput(document.getElementById("sync-repo"), ${JSON.stringify(join(work, "origin.git"))});
      window.__e2e.setInput(document.getElementById("sync-ref"), "main");
      return true;
    })()`);
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "保存并立即对账")`), "点不到保存并立即对账");
    await waitFor(cdp, `document.body.innerText.includes("新增：teamskill")`, "对账装上 teamskill", 60_000);
    assert(existsSync(join(HOME, ".claude", "skills", "teamskill")), "junction 没落地");
    await cdp.shot("11-local-sync");
    // hook：给 Cursor 安装（假 home 里预建了 .cursor，检测为已检测）
    assert(await cdp.eval<boolean>(`window.__e2e.clickWithin("cursor", "安装")`), "点不到 Cursor 安装");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "确认安装")`), "点不到确认安装");
    await waitFor(cdp, `document.body.innerText.includes("已装 1 个工具")`, "hook 计数翻正", 30_000);
    const hooksFile = join(HOME, ".cursor", "hooks.json");
    assert(existsSync(hooksFile), "hooks.json 没写出来");
    const hooksContent = readFileSync(hooksFile, "utf8");
    assert(hooksContent.includes("hook ") && hooksContent.includes("--tool cursor"), "hooks.json 里没有 lumen 的 cursor 条目");
    assert(await cdp.eval<boolean>(`window.__e2e.clickWithin("cursor", "卸载")`), "点不到 Cursor 卸载");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "确认卸载")`), "点不到确认卸载");
    await waitFor(cdp, `document.body.innerText.includes("未装任何工具")`, "hook 卸载回滚", 30_000);
    // 卸载只摘 lumen 自己的条目；hooks.json 是该工具的共享文件，留空壳是正常语义。
    const hooksAfter = existsSync(hooksFile) ? readFileSync(hooksFile, "utf8") : "";
    assert(!hooksAfter.includes("--tool cursor"), "卸载后 hooks.json 里还有 cursor 条目");
    // 关闭对账并卸载（两步确认）
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "关闭并卸载")`), "点不到关闭并卸载");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "确认关闭并卸载？")`), "点不到确认关闭并卸载");
    await waitFor(
      cdp,
      `document.body.innerText.includes("已卸载") || document.body.innerText.includes("对账已关闭")`,
      "对账关闭",
      60_000,
    );
    assert(!existsSync(join(HOME, ".claude", "skills", "teamskill")), "关闭对账后 junction 应被卸掉");
    await cdp.shot("11-local-off");
  }, cdp);

  // 12) 管理：建用户 + ACL 矩阵授权。
  await step("管理（建用户与 ACL）", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.navLink("管理")`), "点不到「管理」");
    await waitFor(cdp, `location.pathname === "/admin" && !!document.getElementById("new-username")`, "管理页");
    await cdp.eval(`(() => {
      window.__e2e.setInput(document.getElementById("new-username"), "guiuser");
      window.__e2e.setInput(document.getElementById("new-password"), "GuiPass123");
      document.querySelector("#new-username").closest("form").requestSubmit();
      return true;
    })()`);
    await waitFor(cdp, `document.body.innerText.includes("guiuser")`, "新用户出现在表里");
    await cdp.shot("12-admin-users");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "权限矩阵")`), "点不到权限矩阵 tab");
    await waitFor(cdp, `document.body.innerText.includes("github.com/team/repo")`, "矩阵出现仓库");
    assert(await cdp.eval<boolean>(`window.__e2e.aclCheckMemberRow(${JSON.stringify(memberUser)})`), "点不到 member×repo 的格子");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "保存")`), "点不到保存");
    await waitFor(cdp, `document.body.innerText.includes("权限已保存")`, "授权保存");
    await cdp.shot("12-admin-acl");
  }, cdp);

  // 12b) 主题切换：☀️ 翻 <html> 的 .light 类 + 写 settings.json（Node 断言文件），
  // 走查亮色下的会话页，再切回深色。
  await step("主题切换", async () => {
    // 持久化是「发完不管」的 POST：点完立刻读是另一条连接上的 GET，服务端不保证
    // 先处理 POST——必须轮询到持久化的值到位，不能断言一次读的结果。
    const persistedIs = (want: string) =>
      `(async () => { const r = await fetch("/api/ui-theme", { credentials: "include" }); return (await r.json()).theme === ${JSON.stringify(want)}; })()`;
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "☀️")`), "点不到主题按钮");
    await waitFor(cdp, `document.documentElement.classList.contains("light")`, "亮色类挂上");
    await waitFor(cdp, persistedIs("light"), "壳记住 light");
    assert(existsSync(join(work, "cfg", "settings.json")), "settings.json 应存在");
    assert(readFileSync(join(work, "cfg", "settings.json"), "utf8").includes(`"theme": "light"`), "settings.json 应记录 light");
    const bodyBg = await cdp.eval<string>(`getComputedStyle(document.body).backgroundColor`);
    assert(!bodyBg.includes("24, 24, 27"), `亮色下页面底色应翻浅，得到 ${bodyBg}`);
    await cdp.shot("12b-theme-light");
    // 亮色已持久化：整页重载后 <html> 从一开始就带着 .light（壳按 settings.json
    // 预挂，首帧就是对的颜色，不闪深色）。DOMContentLoaded 时主脚本的同步段已经
    // 跑完、异步读壳还没回来——那一刻类还在，就说明是页面自带的而不是之后补的。
    const probe = (await cdp.send("Page.addScriptToEvaluateOnNewDocument", {
      source: `document.addEventListener("DOMContentLoaded", () => { window.__e2eFirstTheme = document.documentElement.className; });`,
    })) as { identifier: string };
    await cdp.eval(`location.assign("/projects"); true`);
    await waitFor(cdp, `${READY} && location.pathname === "/projects"`, "亮色下重载");
    await cdp.send("Page.removeScriptToEvaluateOnNewDocument", { identifier: probe.identifier });
    await injectHelpers(cdp);
    assert((await cdp.eval<string>("window.__e2eFirstTheme")) === "light", "重载后首帧应已是亮色（壳预挂 .light）");
    assert(await cdp.eval<boolean>(`document.documentElement.classList.contains("light")`), "重载后应仍是亮色");
    // 路由懒加载 + 页面自己在加载期不渲染顶栏：等主题按钮回来再点，不能假定重载完就有。
    await waitFor(cdp, `Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "🌙")`, "主题按钮回来");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "🌙")`), "点不到主题按钮");
    await waitFor(cdp, `!document.documentElement.classList.contains("light")`, "切回深色");
    await waitFor(cdp, persistedIs("dark"), "壳记住 dark");
  }, cdp);

  // 13) 注销：设备优先退出——吊销用户会话、清用户令牌；设备身份与后台采集保留
  //（退出不断采，shell.go handleShellLogout 设备优先分支）。
  await step("注销（吊销会话、清用户令牌；采集保留）", async () => {
    // 「退出」要等登录态查询回来才渲染（上一步刚整页重载过）：等到它在再点。
    await waitFor(cdp, `Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "退出")`, "退出按钮出现");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "退出")`), "点不到退出");
    await waitFor(cdp, `Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "确认退出？")`, "确认态");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "确认退出？")`), "点不到确认退出");
    // 吊销与清令牌要一两秒：壳内注销不跳登录页，原地切回未登录视角（「登录」回来）。
    await waitFor(cdp, `Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "登录")`, "退出后原地回到未登录视角", 30_000);
    await injectHelpers(cdp);
    const me = await cdp.eval<number>(`window.__e2e.api("/api/me")`);
    assert(me === 401, `退出后 /api/me 应 401，得到 ${me}`);
    const keptRunning = await cdp.eval<boolean>(
      `(async () => { const r = await fetch("/api/shell", { credentials: "include" }); const s = await r.json(); return s.watchRunning === true && s.deviceReady === true; })()`,
    );
    assert(keptRunning, "设备优先注销应保留后台采集与设备就绪（退出不断采）");
    await cdp.shot("13-logged-out");
  }, cdp);

  // 14) 成员二次登录（弹窗）：权限走查（有会话 / 有项目 / 无管理入口）。
  await step("成员权限走查", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "登录")`), "点不到右上角「登录」");
    await waitFor(cdp, `!!document.querySelector('[aria-labelledby="login-modal-title"]')`, "登录弹窗出现");
    await cdp.eval(`(() => {
      window.__e2e.setInput(document.getElementById("modal-username"), ${JSON.stringify(memberUser)});
      window.__e2e.setInput(document.getElementById("modal-password"), ${JSON.stringify(memberPass)});
      document.querySelector('[aria-labelledby="login-modal-title"] form').requestSubmit();
      return true;
    })()`);
    await waitFor(cdp, `Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "退出")`, "成员登录完成");
    await injectHelpers(cdp);
    // 弹窗登录成功后原地刷新当前页；先回会话页再走查，不假设登录后一定是 "/"。
    if ((await cdp.eval<string>("location.pathname")) !== "/") {
      assert(await cdp.eval<boolean>(`window.__e2e.navLink("会话")`), "点不到会话");
    }
    await waitFor(cdp, `${READY} && location.pathname === "/" && !document.body.innerText.includes("加载中")`, "成员的会话页");
    await injectHelpers(cdp);
    // 仓库授权过 → 能看到 admin 采集的会话；没有管理入口。
    await waitFor(cdp, `document.body.innerText.includes("gpt-5.2-codex")`, "成员能看到被授权的会话");
    const noAdmin = await cdp.eval<boolean>(`!Array.from(document.querySelectorAll("a")).some((a) => a.textContent.trim() === "管理")`);
    assert(noAdmin, "成员不应看到管理入口");
    assert(await cdp.eval<boolean>(`window.__e2e.navLink("项目")`), "点不到项目");
    await waitFor(cdp, `document.body.innerText.includes("GUI 冒烟项目")`, "成员看到项目");
    await cdp.shot("14-member");
    // 统计页：普通成员只有「我的」——没有范围下拉，也没有成员表。
    assert(await cdp.eval<boolean>(`window.__e2e.navLink("统计")`), "点不到统计");
    await waitFor(
      cdp,
      `${READY} && location.pathname === "/stats" && document.body.innerText.includes("我的数字")`,
      "成员的统计页",
    );
    assert(
      await cdp.eval<boolean>(`document.querySelectorAll("select, tbody").length === 0`),
      "普通成员不应看到范围下拉或成员表",
    );
    await cdp.shot("14-member-stats");
  }, cdp);

  // 15) 成员退出 + 全程无未捕获异常。壳内注销原地切回未登录视角，不跳登录页。
  await step("成员退出与页面健康", async () => {
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "退出")`), "点不到退出");
    assert(await cdp.eval<boolean>(`window.__e2e.clickText("button", "确认退出？")`), "点不到确认退出");
    await waitFor(cdp, `Array.from(document.querySelectorAll("button")).some((b) => b.textContent.trim() === "登录")`, "回到未登录视角", 30_000);
    assert(cdp.exceptions.length === 0, `页面异常：\n${cdp.exceptions.join("\n")}`);
    await cdp.shot("15-member-out");
  }, cdp);

  console.log(`截图：${shots}`);
} catch (e) {
  console.error(String(e));
  code = 1;
} finally {
  try {
    killWatchers(); // 兜底：e2e 中途失败时清掉本环境的 watcher
  } catch {
    // 收尾失败不该盖住真正的测试结果
  }
  killTree();
}
process.exit(code);
