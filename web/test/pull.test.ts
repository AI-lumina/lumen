// 同步到本地（PullDialog 的纯逻辑）：错误码 → 人话、目录建议原因 → 标签。
// 直接驱动打包前的前端源码（放 test/ 下，不参与 tsc 的页面类型检查）。
// shell.ts 在模块加载时读 document：先换成桩，再动态 import。

import { expect, test } from "bun:test";

function stubDom() {
  const g = globalThis as unknown as { document: unknown; window: unknown };
  g.document = { documentElement: { dataset: { lumenShell: "1" } } };
  g.window = {
    location: { pathname: "/t/x", search: "", assign() {}, replace() {} },
  };
}

test("目录建议原因 → 标签", async () => {
  stubDom();
  const { reasonLabel } = await import("../src/lib/pull");
  expect(reasonLabel("own-path")).toBe("会话原目录");
  expect(reasonLabel("same-repo")).toBe("同一仓库");
});

test("同步错误码 → 人话", async () => {
  stubDom();
  const { ApiError } = await import("../src/api");
  const { describePullError } = await import("../src/lib/pull");
  const cases: Array<[string, string]> = [
    ["not_found", "会话不存在或无权查看"],
    ["not_logged_in", "登录已失效，请重新登录"],
    ["source_unsupported", "只支持 Codex 会话"],
    ["dir_not_found", "目录不存在：请选一个本机上已有的目录"],
    ["codex_home_missing", "本机没有检测到 Codex：先打开一次 Codex 再同步"],
    ["too_large", "会话太大，超过 64 MB 上限"],
    ["empty_transcript", "这条会话里没有可同步的消息"],
    ["already_exists", "目标文件已存在，没有覆盖：请重试"],
    ["server_unreachable", "连不上服务器"],
    ["not_configured", "这个构建没有接上同步功能"],
  ];
  for (const [code, want] of cases) {
    expect(describePullError(new ApiError(400, code))).toBe(want);
  }
  // 端点带了人话就用它（比通用文案具体）；其余错误回到「状态码 + 错误码」。
  expect(describePullError(new ApiError(400, "dir_not_found", undefined, "目录不存在：C:\\nope"))).toBe(
    "目录不存在：C:\\nope",
  );
  expect(describePullError(new ApiError(502, "server_error"))).toBe("server_error（HTTP 502）");
  expect(describePullError(new Error("boom"))).toBe("boom");
  expect(describePullError("x")).toBe("同步失败");
});
