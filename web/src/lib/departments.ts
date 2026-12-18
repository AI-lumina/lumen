// 多级树形部门纯函数辅助：供管理后台、会话视角切换器、统计页共用。

import type { DepartmentNode } from "../types";

export const UNASSIGNED_DEPT_ID = "__unassigned__";

/** 把用户粘贴的多行路径文本拆分为非空路径数组（去重保序）。 */
export function parseBatchPathsInput(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim();
    if (!line || seen.has(line)) continue;
    seen.add(line);
    out.push(line);
  }
  return out;
}

/** 构造 parentId -> 子部门列表的映射（根节点用 "" 作为键）。 */
export function buildDepartmentChildrenMap<T extends { id: string; parentId: string | null }>(
  nodes: readonly T[],
): Map<string, T[]> {
  const map = new Map<string, T[]>();
  for (const n of nodes) {
    const key = n.parentId ?? "";
    const list = map.get(key);
    if (list) list.push(n);
    else map.set(key, [n]);
  }
  return map;
}

/** 收集 rootId 及其所有子孙部门 ID（含自身），用于移动防环与子树筛选。 */
export function collectSubtreeIds<T extends { id: string; parentId: string | null }>(
  nodes: readonly T[],
  rootId: string,
): Set<string> {
  const children = buildDepartmentChildrenMap(nodes);
  const visited = new Set<string>();
  const stack = [rootId];
  while (stack.length > 0) {
    const cur = stack.pop()!;
    if (visited.has(cur)) continue;
    visited.add(cur);
    for (const c of children.get(cur) ?? []) {
      stack.push(c.id);
    }
  }
  return visited;
}

/** 在原生 <select> 中展示带层级的部门名称。 */
export function formatDeptSelectLabel(node: Pick<DepartmentNode, "depth" | "name" | "path">): string {
  if (node.depth <= 0) return node.name;
  return `${"\u00A0\u00A0".repeat(node.depth)}└ ${node.name}`;
}

/** 返回一个节点集合中可用于某部门移动目标的合法父部门列表（排除自身及其子孙）。 */
export function validMoveParentOptions<T extends { id: string; parentId: string | null }>(
  nodes: readonly T[],
  movingId: string,
): T[] {
  const blocked = collectSubtreeIds(nodes, movingId);
  return nodes.filter((n) => !blocked.has(n.id));
}
