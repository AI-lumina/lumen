#!/usr/bin/env node
// 真实 Codex 的端到端验收（可选）：验证 lumen 同步出来的会话 Codex 真的认识。
// 设计 docs/superpowers/specs/2026-12-10-session-pull-design.md §11.3。
//
//   会话列表里有它 → 能读出轮次 → resume → 发一条跟进消息，假模型端点收到的输入里
//   是「完整同步历史 + 跟进消息」、model 是本机配置的那个（不是原作者的）→
//   `codex exec resume` 同样成立。
//
// 用法：node session-pull-codex-e2e.mjs <codex.exe> <隔离的 CODEX_HOME> <线程 id> <应出现在模型输入里的文本>…
// <隔离的 CODEX_HOME> 里必须已经有同步出来的 rollout。脚本会改写其中的 config.toml
// （把会话用的那个 provider 指向本地的假模型端点）——所以拒绝真实的 ~/.codex。环境里
// 的 OPENAI_* / CHATGPT_* / CODEX_API_KEY 先抹掉；会话用的是内置 openai provider 时再放
// 一个假密钥（Codex 要求有凭据才发请求；它只会被发给本机的假端点）。假端点录下请求后
// 故意答 500。末行输出 ok = 通过。
import { spawn } from "node:child_process";
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { homedir } from "node:os";
import { join, resolve } from "node:path";

const [exe, homeArg, threadId, ...expectText] = process.argv.slice(2);
if (!exe || !homeArg || !threadId || expectText.length === 0) {
  console.error("用法：node session-pull-codex-e2e.mjs <codex.exe> <隔离的 CODEX_HOME> <线程 id> <应出现在模型输入里的文本>…");
  process.exit(2);
}
const home = resolve(homeArg);
if (home.toLowerCase() === join(homedir(), ".codex").toLowerCase()) {
  console.error(`拒绝：CODEX_HOME 不能是真实的 ~/.codex（脚本会改写其中的 config.toml）：${home}`);
  process.exit(2);
}
const FOLLOW_UP_APP = "LUMEN-E2E follow-up (app-server): what did we conclude above?";
const FOLLOW_UP_CLI = "LUMEN-E2E follow-up (cli exec resume): and what was the first question?";
// 本机 config.toml 里写的模型。会话文件不带模型，续聊必须用它。
const LOCAL_MODEL = "gpt-5-codex";

// ── 假模型端点：录下每个请求，答 500 ──
const captures = [];
const fake = createServer((req, res) => {
  const chunks = [];
  req.on("data", (c) => chunks.push(c));
  req.on("end", () => {
    if (req.method === "GET") {
      res.writeHead(200, { "content-type": "application/json" });
      res.end('{"data":[]}');
      return;
    }
    captures.push({ url: req.url, encoding: req.headers["content-encoding"] ?? "", body: Buffer.concat(chunks).toString("utf8") });
    res.writeHead(500, { "content-type": "application/json" });
    res.end(JSON.stringify({ error: { message: "lumen-e2e: captured on purpose", type: "server_error" } }));
  });
});
await new Promise((ok) => fake.listen(0, "127.0.0.1", ok));
const port = fake.address().port;

// 会话用的 provider 写在 session_meta 里（同步时取自同步者的 config.toml）。Codex 的
// 会话列表只显示 provider 在当前配置里的会话，所以假端点必须顶替「这一个」provider。
function findRollout(dir) {
  for (const ent of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, ent.name);
    if (ent.isDirectory()) {
      const hit = findRollout(p);
      if (hit) return hit;
    } else if (ent.name.endsWith(`-${threadId}.jsonl`)) {
      return p;
    }
  }
  return null;
}
const rollout = findRollout(join(home, "sessions"));
if (!rollout) {
  console.log(`FAIL ${home}/sessions 下没有线程 ${threadId} 的 rollout`);
  fake.close();
  process.exit(1);
}
const provider = JSON.parse(readFileSync(rollout, "utf8").split("\n")[0]).payload.model_provider;
const baseUrl = `http://127.0.0.1:${port}/v1`;
// 内置的 openai provider 不许在 model_providers 里改地址，顶层 openai_base_url 可以；
// 自定义 provider 则登记同一个 id。
const configLines =
  provider === "openai"
    ? [`model = "${LOCAL_MODEL}"`, 'model_provider = "openai"', `openai_base_url = "${baseUrl}"`, ""]
    : [
        `model = "${LOCAL_MODEL}"`,
        `model_provider = "${provider}"`,
        "",
        `[model_providers."${provider}"]`,
        `name = "${provider}"`,
        `base_url = "${baseUrl}"`,
        'wire_api = "responses"',
        "requires_openai_auth = false",
        "request_max_retries = 0",
        "stream_max_retries = 0",
        "",
      ];
writeFileSync(join(home, "config.toml"), configLines.join("\n"));

let finished = false;
function cleanup() {
  if (finished) return;
  finished = true;
  child.kill();
  cli?.kill();
  fake.close();
}
function fail(msg) {
  console.log(`FAIL ${msg}`);
  cleanup();
  process.exit(1);
}
process.on("exit", cleanup);

// ── app-server（stdio 上的 JSON-RPC）──
const env = { ...process.env, CODEX_HOME: home };
for (const k of Object.keys(env)) {
  if (/^(OPENAI_|CHATGPT_|CODEX_API_KEY)/i.test(k)) delete env[k];
}
if (provider === "openai") env.OPENAI_API_KEY = "lumen-e2e-fake-key"; // 只会发给上面的本机假端点
const child = spawn(exe, ["app-server", "--listen", "stdio://"], { env, stdio: ["pipe", "pipe", "pipe"] });
let cli = null;
let buf = "";
const pending = new Map();
let nextId = 1;
child.stderr.on("data", (d) => {
  const s = d.toString().trim();
  if (s && process.env.E2E_VERBOSE) process.stderr.write(`[codex] ${s.slice(0, 300)}\n`);
});
child.stdout.on("data", (d) => {
  buf += d.toString();
  let nl;
  while ((nl = buf.indexOf("\n")) >= 0) {
    const line = buf.slice(0, nl);
    buf = buf.slice(nl + 1);
    if (!line.trim()) continue;
    let msg;
    try {
      msg = JSON.parse(line);
    } catch {
      continue;
    }
    if (msg.id !== undefined && pending.has(msg.id)) {
      pending.get(msg.id)(msg);
      pending.delete(msg.id);
    }
  }
});
function call(method, params) {
  const id = nextId++;
  return new Promise((settle) => {
    pending.set(id, settle);
    child.stdin.write(JSON.stringify({ jsonrpc: "2.0", id, method, params: params ?? {} }) + "\n");
  });
}
const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms));

// 假端点答 500 后 Codex 会重试，所以不按「第几个请求」找，按请求里带着哪条跟进消息找。
async function waitForCapture(marker, ms, what) {
  const deadline = Date.now() + ms;
  while (!captures.some((c) => c.body.includes(marker))) {
    if (Date.now() > deadline) fail(`${what}：${ms}ms 内没有等到`);
    await sleep(100);
  }
  return captures.find((c) => c.body.includes(marker));
}

// checkHistory：一次模型请求的 input 里，每段期望文本都出现，且最后一条是跟进消息。
function checkHistory(cap, followUp) {
  if (cap.encoding) fail(`模型请求带 Content-Encoding: ${cap.encoding}，脚本不会解压`);
  let body;
  try {
    body = JSON.parse(cap.body);
  } catch {
    fail(`模型请求不是 JSON：${cap.body.slice(0, 200)}`);
  }
  if (body.model !== LOCAL_MODEL) {
    fail(`模型请求里的 model 是 ${JSON.stringify(body.model)}，不是本机配置的 ${LOCAL_MODEL}`);
  }
  const input = body.input;
  if (!Array.isArray(input)) fail(`模型请求没有 input 数组：${Object.keys(body).join(",")}`);
  const texts = input.map((it) => {
    if (it.type === "message") return (it.content ?? []).map((c) => c.text ?? "").join("\n");
    if (it.type === "function_call") return `${it.name} ${it.arguments ?? ""}`;
    if (it.type === "function_call_output") return String(it.output ?? "");
    return "";
  });
  for (const want of expectText) {
    if (!texts.some((t) => t.includes(want))) {
      fail(`模型输入里没有同步历史里的 ${JSON.stringify(want)}（共 ${input.length} 项）`);
    }
  }
  const last = texts[texts.length - 1] ?? "";
  if (!last.includes(followUp)) fail(`模型输入的最后一条不是跟进消息：${JSON.stringify(last.slice(0, 120))}`);
  console.log(`PASS 模型输入：${input.length} 项，同步历史 ${expectText.length}/${expectText.length} 段都在，最后一条是跟进消息；model=${body.model}（取自本机配置）`);
}

// 1) 会话列表里有它。刚启动时回填扫描可能还没扫到这个文件：轮询到出现为止。
await call("initialize", { clientInfo: { name: "lumen-e2e", title: "lumen e2e", version: "0.0.0" } });
child.stdin.write(JSON.stringify({ jsonrpc: "2.0", method: "initialized" }) + "\n");
let entry;
let list;
for (let i = 0; i < 50 && !entry; i++) {
  list = await call("thread/list", { limit: 50 });
  entry = (list.result?.data ?? []).find((t) => t.id === threadId);
  if (!entry) await sleep(400);
}
if (!entry) fail(`thread/list 里没有 ${threadId}：${JSON.stringify(list).slice(0, 300)}`);
console.log(`PASS thread/list 里有这条会话（provider ${provider}；预览：${JSON.stringify(entry.preview)}）`);

// 2) 能读出轮次。
const turns = await call("thread/turns/list", { threadId });
const turnList = turns.result?.data ?? turns.result?.turns ?? [];
if (!Array.isArray(turnList) || turnList.length === 0) {
  fail(`thread/turns/list 读不出轮次：${JSON.stringify(turns).slice(0, 300)}`);
}
console.log(`PASS thread/turns/list 读出 ${turnList.length} 个轮次`);

// 3) resume + 跟进消息。
const resumed = await call("thread/resume", { threadId, excludeTurns: true });
if (resumed.error || resumed.result?.thread?.id !== threadId) {
  fail(`thread/resume 失败：${JSON.stringify(resumed).slice(0, 300)}`);
}
console.log(`PASS thread/resume（工作目录：${resumed.result.thread.environments?.[0]?.cwd ?? "?"}）`);
await call("turn/start", { threadId, input: [{ type: "text", text: FOLLOW_UP_APP, text_elements: [] }] });
checkHistory(await waitForCapture(FOLLOW_UP_APP, 30000, "app-server 的跟进消息没有打到模型端点"), FOLLOW_UP_APP);

// 4) `codex exec resume`：真实 CLI 的续聊路径。先收掉 app-server，只剩 CLI 一个客户端。
child.kill();
cli = spawn(exe, ["exec", "resume", threadId, FOLLOW_UP_CLI], { env, stdio: ["ignore", "pipe", "pipe"] });
cli.on("error", () => {});
const cliCapture = await waitForCapture(FOLLOW_UP_CLI, 60000, "codex exec resume 没有打到模型端点");
await sleep(1500);
cleanup();
checkHistory(cliCapture, FOLLOW_UP_CLI);
console.log("ok");
