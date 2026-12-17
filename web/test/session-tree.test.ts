import { describe, expect, test } from "bun:test";
import {
  compactSourceMeta,
  computeMenuPosition,
  matchesTranscriptSearch,
  sessionMenuCapabilities,
  toggleExpandedSet,
} from "../src/lib/session-tree";

describe("computeMenuPosition", () => {
  test("空间充足时直接落在点击坐标右下方", () => {
    expect(computeMenuPosition(120, 200, 180, 140, 1280, 800)).toEqual({
      left: 120,
      top: 200,
    });
  });

  test("右侧与底部溢出时自动向左上方翻转", () => {
    expect(computeMenuPosition(1200, 740, 180, 140, 1280, 800)).toEqual({
      left: 1020,
      top: 600,
    });
  });

  test("极小视口下钳制到安全边距，避免负坐标", () => {
    expect(computeMenuPosition(50, 40, 220, 200, 240, 220)).toEqual({
      left: 8,
      top: 8,
    });
  });
});

describe("sessionMenuCapabilities", () => {
  test("未登录时关联任务与分享均禁用并给出提示", () => {
    const cap = sessionMenuCapabilities({
      loggedIn: false,
      meName: "",
      transcriptUsername: "alice",
    });
    expect(cap.canLinkTask).toBe(false);
    expect(cap.canShare).toBe(false);
    expect(cap.linkTaskHint).toContain("登录");
    expect(cap.shareHint).toContain("登录");
  });

  test("本人上传的会话同时允许关联任务与分享", () => {
    const cap = sessionMenuCapabilities({
      loggedIn: true,
      meName: "alice",
      transcriptUsername: "alice",
    });
    expect(cap.canLinkTask).toBe(true);
    expect(cap.linkTaskLabel).toBe("关联任务");
    expect(cap.canShare).toBe(true);
    expect(cap.shareLabel).toBe("分享");
  });

  test("他人上传的会话允许只读查看关联任务，禁止分享", () => {
    const cap = sessionMenuCapabilities({
      loggedIn: true,
      meName: "alice",
      transcriptUsername: "bob",
    });
    expect(cap.canLinkTask).toBe(true);
    expect(cap.linkTaskLabel).toBe("查看关联任务");
    expect(cap.canShare).toBe(false);
  });
});

describe("toggleExpandedSet", () => {
  test("展开与折叠互为逆操作且不修改原集合", () => {
    const origin = new Set(["~/proj-a"]);
    const added = toggleExpandedSet(origin, "~/proj-b");
    expect(origin.has("~/proj-b")).toBe(false);
    expect([...added]).toEqual(["~/proj-a", "~/proj-b"]);

    const collapsed = toggleExpandedSet(added, "~/proj-a");
    expect([...collapsed]).toEqual(["~/proj-b"]);
  });
});

describe("matchesTranscriptSearch", () => {
  const row = {
    model: "claude-opus-4-6",
    username: "alice",
    deviceName: "MacBook-Pro",
    cwd: "~\\IdeaProjects\\lumen",
  };

  test("空搜索恒匹配，模型/用户/设备/目录名/路径均不区分大小写匹配", () => {
    expect(matchesTranscriptSearch(row, "")).toBe(true);
    expect(matchesTranscriptSearch(row, "OPUS")).toBe(true);
    expect(matchesTranscriptSearch(row, "ali")).toBe(true);
    expect(matchesTranscriptSearch(row, "macbook")).toBe(true);
    expect(matchesTranscriptSearch(row, "lumen")).toBe(true);
    expect(matchesTranscriptSearch(row, "ideaprojects")).toBe(true);
    expect(matchesTranscriptSearch(row, "not-found")).toBe(false);
  });
});

describe("compactSourceMeta", () => {
  test("映射已知来源与兜底来源", () => {
    expect(compactSourceMeta("claude-code").label).toBe("Claude");
    expect(compactSourceMeta("codex").label).toBe("Codex");
    expect(compactSourceMeta("zcode").label).toBe("ZCode");
    expect(compactSourceMeta("antigravity").label).toBe("AGY");
    expect(compactSourceMeta("cursor").label).toBe("cursor");
    expect(compactSourceMeta("").label).toBe("未知");
  });
});
