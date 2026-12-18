import { describe, expect, test } from "bun:test";
import {
  buildDepartmentChildrenMap,
  collectSubtreeIds,
  formatDeptSelectLabel,
  parseBatchPathsInput,
  validMoveParentOptions,
} from "../src/lib/departments";

const sample = [
  { id: "tech", parentId: null, name: "技术中心", path: "技术中心", depth: 0 },
  { id: "pay", parentId: "tech", name: "支付部", path: "技术中心 / 支付部", depth: 1 },
  { id: "settle", parentId: "pay", name: "结算组", path: "技术中心 / 支付部 / 结算组", depth: 2 },
  { id: "prod", parentId: null, name: "产品中心", path: "产品中心", depth: 0 },
];

describe("departments helpers", () => {
  test("parseBatchPathsInput 过滤空行并去重保序", () => {
    expect(
      parseBatchPathsInput("  技术中心/支付部 \n\n技术中心/支付部\r\n产品中心/增长部\n"),
    ).toEqual(["技术中心/支付部", "产品中心/增长部"]);
  });

  test("buildDepartmentChildrenMap 与 collectSubtreeIds 正确展开多级子树", () => {
    const children = buildDepartmentChildrenMap(sample);
    expect(children.get("")?.map((n) => n.id)).toEqual(["tech", "prod"]);
    expect(children.get("tech")?.map((n) => n.id)).toEqual(["pay"]);

    const sub = collectSubtreeIds(sample, "tech");
    expect([...sub].sort()).toEqual(["pay", "settle", "tech"]);
  });

  test("validMoveParentOptions 排除自身及所有子孙节点防环", () => {
    expect(validMoveParentOptions(sample, "tech").map((n) => n.id)).toEqual(["prod"]);
    expect(validMoveParentOptions(sample, "pay").map((n) => n.id)).toEqual(["tech", "prod"]);
  });

  test("formatDeptSelectLabel 按深度缩进", () => {
    expect(formatDeptSelectLabel(sample[0])).toBe("技术中心");
    expect(formatDeptSelectLabel(sample[2])).toContain("└ 结算组");
  });
});
