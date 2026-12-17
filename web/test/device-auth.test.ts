// 设备优先采集与右上角登录的前端契约单测：
//   - isLoginRequiredError / isServerNotConfiguredError 判定
//   - transcriptAuthorLabel 展示优先级（username > 未绑定 · deviceName > 未绑定设备）
//   - 桌面壳（inShell === true）下 401 不跳转 /login、fetchMeOptional 静默返回 null
//
// shell.ts 在模块加载时读 document：先换成桩，再动态 import。

import { expect, test } from "bun:test";

function stubShellDom(assigned: string[]) {
  const g = globalThis as unknown as {
    document: unknown;
    window: unknown;
    fetch: unknown;
  };
  g.document = { documentElement: { dataset: { lumenShell: "1" } } };
  g.window = {
    location: {
      pathname: "/projects",
      search: "",
      assign: (u: string) => assigned.push(u),
      replace: (u: string) => assigned.push(u),
    },
  };
  return g;
}

test("isLoginRequiredError 识别 401 登录错误码", async () => {
  stubShellDom([]);
  const { ApiError, isLoginRequiredError } = await import("../src/api");

  expect(isLoginRequiredError(new ApiError(401, "user_login_required"))).toBe(true);
  expect(isLoginRequiredError(new ApiError(401, "unauthorized"))).toBe(true);
  expect(isLoginRequiredError(new ApiError(401, "not_logged_in"))).toBe(true);

  expect(isLoginRequiredError(new ApiError(401, "invalid_credentials"))).toBe(false);
  expect(isLoginRequiredError(new ApiError(403, "unauthorized"))).toBe(false);
  expect(isLoginRequiredError(new ApiError(400, "user_login_required"))).toBe(false);
  expect(isLoginRequiredError(new Error("user_login_required"))).toBe(false);
  expect(isLoginRequiredError(null)).toBe(false);
  expect(isLoginRequiredError(undefined)).toBe(false);
});

test("isServerNotConfiguredError 识别 400 server_not_configured", async () => {
  stubShellDom([]);
  const { ApiError, isServerNotConfiguredError } = await import("../src/api");

  expect(isServerNotConfiguredError(new ApiError(400, "server_not_configured"))).toBe(true);
  expect(isServerNotConfiguredError(new ApiError(400, "bad_request"))).toBe(false);
  expect(isServerNotConfiguredError(new ApiError(401, "server_not_configured"))).toBe(false);
  expect(isServerNotConfiguredError(new Error("server_not_configured"))).toBe(false);
  expect(isServerNotConfiguredError(null)).toBe(false);
});

test("transcriptAuthorLabel 作者展示优先级与兜底", async () => {
  const { transcriptAuthorLabel } = await import("../src/lib/format");

  expect(transcriptAuthorLabel("alice", "MacBook-Pro")).toBe("alice");
  expect(transcriptAuthorLabel("alice", "")).toBe("alice");
  expect(transcriptAuthorLabel("", "MacBook-Pro")).toBe("未绑定 · MacBook-Pro");
  expect(transcriptAuthorLabel("   ", "  Win-PC  ")).toBe("未绑定 · Win-PC");
  expect(transcriptAuthorLabel(null, "DevBox")).toBe("未绑定 · DevBox");
  expect(transcriptAuthorLabel("", "")).toBe("未绑定设备");
  expect(transcriptAuthorLabel("  ", "  ")).toBe("未绑定设备");
  expect(transcriptAuthorLabel(null, undefined)).toBe("未绑定设备");
});

test("桌面壳内 401 不强制跳转 /login，fetchMeOptional 静默返回 null", async () => {
  const assigned: string[] = [];
  const g = stubShellDom(assigned);
  let nextResp: Response;
  g.fetch = async () => nextResp;

  const { api, ApiError, fetchMeOptional } = await import("../src/api");

  // 1) api() 在壳内收到 401 user_login_required：抛 ApiError，不跳 /login
  nextResp = new Response(JSON.stringify({ error: "user_login_required" }), {
    status: 401,
    headers: { "Content-Type": "application/json" },
  });
  const err = (await api("/api/projects").catch((e) => e)) as InstanceType<typeof ApiError>;
  expect(err).toBeInstanceOf(ApiError);
  expect(err.status).toBe(401);
  expect(err.code).toBe("user_login_required");
  expect(assigned).toEqual([]);

  // 2) fetchMeOptional() 在壳内收到 401 user_login_required 返回 null
  nextResp = new Response(JSON.stringify({ error: "user_login_required" }), {
    status: 401,
    headers: { "Content-Type": "application/json" },
  });
  expect(await fetchMeOptional()).toBeNull();
  expect(assigned).toEqual([]);

  // 3) fetchMeOptional() 在壳内收到 400 server_not_configured 返回 null
  nextResp = new Response(JSON.stringify({ error: "server_not_configured" }), {
    status: 400,
    headers: { "Content-Type": "application/json" },
  });
  expect(await fetchMeOptional()).toBeNull();

  // 4) fetchMeOptional() 遇到 500 错误原样抛出
  nextResp = new Response(JSON.stringify({ error: "internal" }), {
    status: 500,
    headers: { "Content-Type": "application/json" },
  });
  const err500 = (await fetchMeOptional().catch((e) => e)) as InstanceType<typeof ApiError>;
  expect(err500).toBeInstanceOf(ApiError);
  expect(err500.status).toBe(500);
});

test("removeQueries(inactive) + resetQueries() 会清除非活跃缓存并触发活跃 QueryObserver 重拉", async () => {
  const { QueryClient, QueryObserver } = await import("@tanstack/react-query");

  // 1) 对比验证：clear() + invalidateQueries() 会销毁 cache 且不触发已挂载 observer 重拉
  {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    let calls = 0;
    const obs = new QueryObserver<string>(qc, {
      queryKey: ["team-projects"],
      queryFn: async () => `v${++calls}`,
    });
    const seen: Array<string | undefined> = [];
    const unsub = obs.subscribe((res) => seen.push(res.data));
    await new Promise((r) => setTimeout(r, 20));
    expect(calls).toBe(1);
    expect(obs.getCurrentResult().data).toBe("v1");

    qc.clear();
    await qc.invalidateQueries();
    await new Promise((r) => setTimeout(r, 20));
    expect(calls).toBe(1);
    unsub();
    qc.clear();
  }

  // 2) 正确做法：先 removeQueries({ type: "inactive" }) 清理未挂载页面缓存，再 resetQueries() 重拉活跃订阅者
  {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // 放入一条非活跃（未挂载页面）的旧用户缓存
    qc.setQueryData(["inactive-secret"], { owner: "prev-user" });
    expect(qc.getQueryData(["inactive-secret"])).toEqual({ owner: "prev-user" });

    let authed = false;
    let calls = 0;
    const obs = new QueryObserver<string>(qc, {
      queryKey: ["team-projects"],
      queryFn: async () => {
        calls += 1;
        if (!authed) throw new Error("user_login_required");
        return `projects-after-login-${calls}`;
      },
    });
    const unsub = obs.subscribe(() => {});
    await new Promise((r) => setTimeout(r, 20));
    expect(calls).toBe(1);
    expect(obs.getCurrentResult().isError).toBe(true);

    // 模拟登录成功：切换鉴权态后执行 removeQueries(inactive) + resetQueries()
    authed = true;
    qc.removeQueries({ type: "inactive" });
    expect(qc.getQueryData(["inactive-secret"])).toBeUndefined();

    await qc.resetQueries();
    expect(calls).toBe(2);
    expect(obs.getCurrentResult().isError).toBe(false);
    expect(obs.getCurrentResult().data).toBe("projects-after-login-2");

    unsub();
    qc.clear();
  }
});
