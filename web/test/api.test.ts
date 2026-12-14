// api() 的 404 口径（契约测试）：桌面壳的「会话已失效」只能由门卫的标记头
// （X-Lumen-Shell-Session: expired）触发——上游（服务端）自己的纯文本 404 是
// 「接口不存在 / 版本不一致」，必须按普通错误抛出，不能把用户带到 /expired。
//
// 这个测试把 document / window / fetch 换成桩，直接驱动打包前的前端源码；
// 放在 test/ 下（tsconfig 只 include src），不参与 tsc 的页面类型检查。

import { expect, test } from "bun:test";

test("上游 404 与壳掩蔽 404 的区分", async () => {
  const replaced: string[] = [];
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
      assign: (u: string) => replaced.push(u),
      replace: (u: string) => replaced.push(u),
    },
  };
  let next: Response;
  g.fetch = async () => next;

  const { api, ApiError } = await import("../src/api");

  // 1) 服务器自己的 404（纯文本、无标记头）：普通错误 + 版本提示，不跳页。
  next = new Response("404 page not found", {
    status: 404,
    headers: { "Content-Type": "text/plain; charset=utf-8" },
  });
  const missing = (await api("/api/projects").catch((e) => e)) as InstanceType<typeof ApiError>;
  expect(missing).toBeInstanceOf(ApiError);
  expect(missing.status).toBe(404);
  expect(missing.code).toBe("endpoint_missing");
  expect(missing.humanMessage ?? "").toContain("服务器没有这个接口");
  expect(replaced).toEqual([]);

  // 2) 壳的门卫掩蔽 404（带标记头）：跳 /expired，错误码固定。
  next = new Response("404 page not found", {
    status: 404,
    headers: { "X-Lumen-Shell-Session": "expired" },
  });
  const expired = (await api("/api/me").catch((e) => e)) as InstanceType<typeof ApiError>;
  expect(expired.code).toBe("shell_session_expired");
  expect(replaced).toEqual(["/expired"]);
});
