// 自更新前端库（web/src/lib/update.ts）的单元测试与 /api/update* 端点契约测试。

import { describe, expect, test } from "bun:test";
import type { UpdateSnapshot } from "../src/lib/update";

// ../src/lib/update 依赖 ../src/api → ../src/shell，后者顶层读取 document.documentElement.dataset。
// 在测试文件顶层提供最小浏览器桩（与 web/test/api.test.ts 风格一致）。
const g = globalThis as unknown as {
  document?: unknown;
  window?: unknown;
  fetch?: unknown;
};
if (!g.document) {
  g.document = { documentElement: { dataset: { lumenShell: "1" } } };
}
if (!g.window) {
  g.window = {
    location: {
      pathname: "/local",
      search: "",
      assign: () => {},
      replace: () => {},
    },
  };
}

function makeSnapshot(overrides: Partial<UpdateSnapshot> = {}): UpdateSnapshot {
  return {
    state: "idle",
    current: "0.2.0",
    commit: "abc1234",
    latest: "",
    notes: "",
    url: "",
    size: 0,
    done: 0,
    total: 0,
    step: "",
    speed: 0,
    stuck: "",
    stuckDir: "",
    error: "",
    retry: false,
    network: false,
    mirror: "",
    quiet: false,
    restarting: false,
    replacedExternally: false,
    blocked: null,
    checkedAt: 0,
    settings: {
      autoCheck: true,
      autoDownload: true,
      everyMinutes: 60,
      mirror: "",
      proxy: "",
    },
    ...overrides,
  };
}

describe("update 纯函数辅助", () => {
  test("shouldShowPill：按状态与 quiet 规则判定顶栏胶囊显隐", async () => {
    const { shouldShowPill } = await import("../src/lib/update");

    expect(shouldShowPill(undefined)).toBe(false);
    expect(shouldShowPill(makeSnapshot({ state: "idle" }))).toBe(false);
    expect(shouldShowPill(makeSnapshot({ state: "checking" }))).toBe(false);
    expect(shouldShowPill(makeSnapshot({ state: "latest" }))).toBe(false);
    expect(shouldShowPill(makeSnapshot({ state: "blocked" }))).toBe(false);
    expect(shouldShowPill(makeSnapshot({ state: "error" }))).toBe(false);

    // downloading 无视 quiet，始终显示
    expect(shouldShowPill(makeSnapshot({ state: "downloading", quiet: false }))).toBe(true);
    expect(shouldShowPill(makeSnapshot({ state: "downloading", quiet: true }))).toBe(true);

    // ready / found / available 仅在 !quiet 时显示
    for (const state of ["ready", "found", "available"] as const) {
      expect(shouldShowPill(makeSnapshot({ state, quiet: false }))).toBe(true);
      expect(shouldShowPill(makeSnapshot({ state, quiet: true }))).toBe(false);
    }
  });

  test("pollIntervalMs：活跃态与重启中 1 秒，其余 60 秒", async () => {
    const { pollIntervalMs } = await import("../src/lib/update");

    expect(pollIntervalMs("checking", false)).toBe(1_000);
    expect(pollIntervalMs("downloading", false)).toBe(1_000);
    expect(pollIntervalMs("ready", true)).toBe(1_000);
    expect(pollIntervalMs(undefined, true)).toBe(1_000);

    expect(pollIntervalMs(undefined, false)).toBe(60_000);
    expect(pollIntervalMs("idle", false)).toBe(60_000);
    expect(pollIntervalMs("latest", false)).toBe(60_000);
    expect(pollIntervalMs("found", false)).toBe(60_000);
    expect(pollIntervalMs("ready", false)).toBe(60_000);
    expect(pollIntervalMs("available", false)).toBe(60_000);
    expect(pollIntervalMs("blocked", false)).toBe(60_000);
    expect(pollIntervalMs("error", false)).toBe(60_000);
  });

  test("formatBytes 与 formatSpeed", async () => {
    const { formatBytes, formatSpeed } = await import("../src/lib/update");

    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(-5)).toBe("0 B");
    expect(formatBytes(Number.NaN)).toBe("0 B");
    expect(formatBytes(512)).toBe("512 B");
    expect(formatBytes(1024)).toBe("1.0 KB");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(formatBytes(12 * 1024 * 1024)).toBe("12.0 MB");
    expect(formatBytes(1.5 * 1024 * 1024 * 1024)).toBe("1.50 GB");

    expect(formatSpeed(undefined)).toBe("");
    expect(formatSpeed(0)).toBe("");
    expect(formatSpeed(-100)).toBe("");
    expect(formatSpeed(2 * 1024 * 1024)).toBe("2.0 MB/s");
  });

  test("formatStep：下载阶段中文文案", async () => {
    const { formatStep } = await import("../src/lib/update");

    expect(formatStep("download")).toBe("正在下载");
    expect(formatStep("retry")).toBe("连接中断，等待重试");
    expect(formatStep("verify")).toBe("正在校验 SHA-256");
    expect(formatStep("unpack")).toBe("正在解包");
    expect(formatStep("")).toBe("");
    expect(formatStep(undefined)).toBe("");
    expect(formatStep("unknown")).toBe("");
  });

  test("downloadPercent：百分比与边界钳制", async () => {
    const { downloadPercent } = await import("../src/lib/update");

    expect(downloadPercent(undefined, undefined)).toBe(0);
    expect(downloadPercent(0, 0)).toBe(0);
    expect(downloadPercent(100, 0)).toBe(0);
    expect(downloadPercent(-10, 100)).toBe(0);
    expect(downloadPercent(25, 100)).toBe(25);
    expect(downloadPercent(1, 3)).toBe(33);
    expect(downloadPercent(120, 100)).toBe(100);
  });

  test("formatVersionTag：确保单 v 前缀不出现 vv，保留非版本字面值", async () => {
    const { formatVersionTag } = await import("../src/lib/update");

    expect(formatVersionTag(undefined)).toBe("");
    expect(formatVersionTag("")).toBe("");
    expect(formatVersionTag("   ")).toBe("");
    expect(formatVersionTag("0.3.0")).toBe("v0.3.0");
    expect(formatVersionTag("v0.3.0")).toBe("v0.3.0");
    expect(formatVersionTag("vv0.3.0")).toBe("v0.3.0");
    expect(formatVersionTag("V1.2.3-rc.1")).toBe("v1.2.3-rc.1");
    expect(formatVersionTag("dev")).toBe("dev");
  });

  test("describeUpdateState：覆盖所有状态及重启/外部替换特例", async () => {
    const { describeUpdateState } = await import("../src/lib/update");

    expect(describeUpdateState(makeSnapshot({ state: "ready", restarting: true }))).toBe("正在重启更新");
    expect(describeUpdateState(makeSnapshot({ state: "idle" }))).toBe("尚未检查");
    expect(describeUpdateState(makeSnapshot({ state: "checking" }))).toBe("正在检查更新");
    expect(describeUpdateState(makeSnapshot({ state: "latest" }))).toBe("已是最新版本");
    expect(describeUpdateState(makeSnapshot({ state: "found" }))).toBe("发现新版本");
    expect(describeUpdateState(makeSnapshot({ state: "downloading" }))).toBe("正在下载更新");
    expect(describeUpdateState(makeSnapshot({ state: "ready", replacedExternally: false }))).toBe("新版本已就绪");
    expect(describeUpdateState(makeSnapshot({ state: "ready", replacedExternally: true }))).toBe("已由外部更新，待重启生效");
    expect(describeUpdateState(makeSnapshot({ state: "available" }))).toBe("发现新版本（需手动更新）");
    expect(describeUpdateState(makeSnapshot({ state: "blocked" }))).toBe("新版本启动被阻止");
    expect(describeUpdateState(makeSnapshot({ state: "error" }))).toBe("更新出错");
  });
  test("safeExternalUrl：仅放行 http/https 外链，拦截危险协议与非法输入", async () => {
    const { safeExternalUrl } = await import("../src/lib/update");

    expect(safeExternalUrl("https://github.com/AI-lumina/lumen/releases/tag/v0.3.0")).toBe(
      "https://github.com/AI-lumina/lumen/releases/tag/v0.3.0",
    );
    expect(safeExternalUrl("  http://127.0.0.1:8080/release  ")).toBe(
      "http://127.0.0.1:8080/release",
    );

    expect(safeExternalUrl("javascript:alert(1)")).toBeNull();
    expect(safeExternalUrl("JaVaScRiPt:alert(1)")).toBeNull();
    expect(safeExternalUrl("data:text/html,<script>alert(1)</script>")).toBeNull();
    expect(safeExternalUrl("file:///C:/Windows/win.ini")).toBeNull();
    expect(safeExternalUrl("/releases/v0.3.0")).toBeNull();
    expect(safeExternalUrl("releases/v0.3.0")).toBeNull();
    expect(safeExternalUrl("")).toBeNull();
    expect(safeExternalUrl("   ")).toBeNull();
    expect(safeExternalUrl(undefined)).toBeNull();
  });
});

describe("update API 封装契约", () => {
  test("五个 /api/update* 端点的路径、方法与请求体", async () => {
    const calls: { url: string; method: string; body?: string }[] = [];
    const origFetch = g.fetch;
    let nextBody: unknown = makeSnapshot({ state: "latest" });
    g.fetch = async (input: string, init?: RequestInit) => {
      calls.push({
        url: input,
        method: init?.method ?? "GET",
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      return new Response(JSON.stringify(nextBody), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    };

    try {
      const mod = await import("../src/lib/update");
      expect(mod.UPDATE_QUERY_KEY).toEqual(["local", "update"]);

      await mod.fetchUpdate();
      await mod.triggerUpdateCheck();
      await mod.triggerUpdateCheck({ download: true, direct: true });
      nextBody = { ok: true };
      await mod.triggerUpdateRestart();
      await mod.dismissUpdatePill();
      nextBody = makeSnapshot({ state: "idle" });
      await mod.saveUpdateSettings({
        autoCheck: false,
        autoDownload: false,
        everyMinutes: 360,
        mirror: "https://ghfast.top/",
        proxy: "direct",
      });
    } finally {
      g.fetch = origFetch;
    }

    expect(calls).toEqual([
      { url: "/api/update", method: "GET", body: undefined },
      { url: "/api/update/check", method: "POST", body: "{}" },
      { url: "/api/update/check", method: "POST", body: JSON.stringify({ download: true, direct: true }) },
      { url: "/api/update/restart", method: "POST", body: "{}" },
      { url: "/api/update/dismiss", method: "POST", body: "{}" },
      {
        url: "/api/update/settings",
        method: "POST",
        body: JSON.stringify({
          autoCheck: false,
          autoDownload: false,
          everyMinutes: 360,
          mirror: "https://ghfast.top/",
          proxy: "direct",
        }),
      },
    ]);
  });
});
