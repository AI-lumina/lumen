// 「我的」清单每一行的动作判定（Shares 页的纯逻辑）：设备上这一份能不能分享、
// 是「开启分享」还是「发布新版本」。直接驱动打包前的前端源码（放 test/ 下，
// 不参与 tsc 的页面类型检查）。

import { expect, test } from "bun:test";
import { catalogAction, clashWhere, describeShareError } from "../src/lib/shares";
import type { CatalogEntry, ShareRow } from "../src/types";

function entry(extra: Partial<CatalogEntry> = {}): CatalogEntry {
  return {
    name: "demo",
    contentSha: "sha-1",
    validName: true,
    nameClash: false,
    devices: [],
    ...extra,
  };
}

function share(extra: Partial<ShareRow> = {}): ShareRow {
  return {
    id: "s1",
    kind: "skill",
    name: "demo",
    ownerUsername: "alice",
    visibility: "team",
    shared: true,
    currentVersion: 1,
    updatedAt: 0,
    ...extra,
  };
}

test("没分享过的条目：开启分享", () => {
  expect(catalogAction(entry(), "skill", [])).toEqual({ type: "share" });
});

test("已发布、本机就是当前版本：已是最新", () => {
  expect(catalogAction(entry(), "skill", [share({ contentSha: "sha-1" })])).toEqual({
    type: "current",
  });
});

test("已发布、本机内容变了：发布新版本，带上分享 id", () => {
  const got = catalogAction(
    entry({ contentSha: "sha-2" }),
    "skill",
    [share({ contentSha: "sha-1" })],
  );
  expect(got).toEqual({ type: "publish", shareId: "s1" });
});

test("同名的分享是另一种类型时不算已发布", () => {
  expect(catalogAction(entry(), "skill", [share({ kind: "mcp" })])).toEqual({
    type: "share",
  });
});

test("名字不能用于分享：不给动作", () => {
  expect(catalogAction(entry({ validName: false }), "skill", [])).toEqual({
    type: "blocked",
    reason: "invalidName",
  });
});

test("进不了清单的条目（带着原因、没有内容）：不给动作", () => {
  expect(
    catalogAction(entry({ contentSha: "", problem: "sub：skill 目录里有链接，无法分享" }), "skill", []),
  ).toEqual({ type: "blocked", reason: "problem" });
});

test("同名不同内容不是拦截理由：照常开启分享或发新版本", () => {
  expect(catalogAction(entry({ nameClash: true }), "skill", [])).toEqual({
    type: "share",
  });
  expect(
    catalogAction(
      entry({ nameClash: true, contentSha: "sha-2" }),
      "skill",
      [share({ contentSha: "sha-1" })],
    ),
  ).toEqual({ type: "publish", shareId: "s1" });
});

test("同名提示要说明这一份是哪个：skill 给路径，MCP 给 agent 与接法", () => {
  expect(
    clashWhere(
      "skill",
      entry({ devices: [{ deviceId: "d1", itemKey: "C:\\u\\.agents\\skills\\demo" }] }),
    ),
  ).toBe("C:\\u\\.agents\\skills\\demo");
  expect(
    clashWhere("mcp", entry({ transport: "http", devices: [{ deviceId: "d1", itemKey: "codex/demo" }] })),
  ).toBe("Codex · HTTP");
  expect(clashWhere("skill", entry())).toBe("");
});

test("分享操作的错误码 → 人话", () => {
  expect(describeShareError("name_in_use")).toBe("你已经分享过同名的条目");
  expect(describeShareError("content_unchanged")).toBe("内容与当前版本相同，没有可发布的变化");
  expect(describeShareError("whatever_x")).toBe("操作失败（whatever_x）");
});
