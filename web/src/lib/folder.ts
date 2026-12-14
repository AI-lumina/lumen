// 工作目录（cwd）的显示名与父目录。服务端只返回 cwd 原值；侧栏、移动端下拉、
// 列表行与搜索都走这两个纯函数，规则见 spec §4.2。

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function normalize(p: string): string {
  return p.replace(/\\/g, "/").replace(/\/+$/, "");
}

/** 文件夹显示名：basename；~ → 主目录；空 → 未归类；ZCode workspace UUID → 工作区 + 短 id。 */
export function folderName(p: string): string {
  if (!p) return "未归类";
  const norm = normalize(p);
  if (norm === "~") return "主目录";
  if (norm === "") return p.startsWith("/") ? "/" : "未归类";
  const base = norm.slice(norm.lastIndexOf("/") + 1);
  if (UUID_RE.test(base) && norm.includes("/.zcode/workspace/")) {
    return `工作区 ${base.slice(0, 8)}`;
  }
  return base || norm;
}

/** 父目录（保留原始分隔符风格）；没有父目录（~、盘符根、空）返回空串。 */
export function folderParent(p: string): string {
  if (!p) return "";
  const norm = normalize(p);
  if (norm === "~" || norm === "") return "";
  const idx = norm.lastIndexOf("/");
  if (idx < 0) return "";
  const parent = norm.slice(0, idx);
  return p.includes("\\") ? parent.replace(/\//g, "\\") : parent;
}
