import { describe, expect, test } from "bun:test";
import {
  buildExpertUsageCommand,
  expertCategoryLabel,
  parseExpertMarkdown,
  parseTagsInput,
} from "../src/lib/experts";

describe("parseExpertMarkdown", () => {
  test("解析标准 frontmatter（副标题、标签、skills 与正文）", () => {
    const raw = `---
name: user-experience-researcher
displayName: 用户体验研究员
subtitle: 体验研究
category: product
tags:
  - 用户研究
  - 可用性测试
description: 专注用户行为分析与可用性测试
emoji: 🔬
vibe: Validates design decisions with real user data.
skills:
  - minimax-docx
  - market-researcher
---

# UX Researcher

请先明确研究问题。`;

    const parsed = parseExpertMarkdown(raw, "user-experience-researcher.md");
    expect(parsed.slug).toBe("user-experience-researcher");
    expect(parsed.name).toBe("用户体验研究员");
    expect(parsed.subtitle).toBe("体验研究");
    expect(parsed.category).toBe("product");
    expect(parsed.tags).toEqual(["用户研究", "可用性测试"]);
    expect(parsed.emoji).toBe("🔬");
    expect(parsed.skills).toEqual(["minimax-docx", "market-researcher"]);
    expect(parsed.prompt).toContain("# UX Researcher");
  });

  test("无 frontmatter 回退与标签/分类映射", () => {
    const parsed = parseExpertMarkdown("# 资深前端专家\n专注性能优化。", "frontend-perf.md");
    expect(parsed.slug).toBe("frontend-perf");
    expect(parsed.name).toBe("frontend-perf");
    expect(parsed.category).toBe("general");
    expect(parsed.prompt).toContain("专注性能优化");
    expect(expertCategoryLabel("product")).toBe("产品设计");
    expect(expertCategoryLabel("engineering")).toBe("技术工程");
    expect(expertCategoryLabel("design")).toBe("视觉设计");
    expect(parseTagsInput("全栈开发, 架构设计，代码质量、全栈开发")).toEqual([
      "全栈开发",
      "架构设计",
      "代码质量",
    ]);
  });
});

describe("buildExpertUsageCommand", () => {
  test("单专家生成简洁一键调用命令", () => {
    const cmd = buildExpertUsageCommand([
      { slug: "user-experience-researcher", name: "用户体验研究员" },
    ]);
    expect(cmd).toContain('expert_get(expert="user-experience-researcher")');
    expect(cmd).toContain("用户体验研究员");
  });

  test("多专家生成协同调用命令并附带项目上下文", () => {
    const cmd = buildExpertUsageCommand(
      [
        { slug: "user-experience-researcher", name: "用户体验研究员" },
        { slug: "rapid-prototyping-engineer", name: "快速原型工程师" },
      ],
      { projectId: "P-1" },
    );
    expect(cmd).toContain(
      'expert_get(expert="user-experience-researcher,rapid-prototyping-engineer", project="P-1")',
    );
    expect(cmd).toContain("同时加载以下 2 位专家设定");
    expect(cmd).toContain("1. 用户体验研究员");
    expect(cmd).toContain("2. 快速原型工程师");
  });
});
