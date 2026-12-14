import { expect, test } from "bun:test";
import { folderName, folderParent } from "../src/lib/folder";

test("folderName / folderParent：目录名、父目录、未归类、ZCode workspace", () => {
  const cases = [
    ["", "未归类", ""],
    ["~", "主目录", ""],
    ["~\\", "主目录", ""],
    ["~\\IdeaProjects\\AI-Chat", "AI-Chat", "~\\IdeaProjects"],
    ["C:\\kunkun\\cad", "cad", "C:\\kunkun"],
    ["C:\\", "C:", ""],
    ["/", "/", ""],
    ["/home/user/proj", "proj", "/home/user"],
    [
      "~\\.zcode\\workspace\\9d6fcd6f-3e7a-47ed-bb24-6099548d35c3",
      "工作区 9d6fcd6f",
      "~\\.zcode\\workspace",
    ],
  ] as const;

  for (const [path, name, parent] of cases) {
    expect(folderName(path)).toBe(name);
    expect(folderParent(path)).toBe(parent);
  }
});
