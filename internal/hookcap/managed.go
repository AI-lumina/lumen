package hookcap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// 安装 manifest（设计 §5.2）：<StateDir>/hooks/managed.json，记「这个文件里有
// lumen 条目」。条目内的识别靠命令里的 lumen hook 标记（hookCmdMarker），卸载
// 按标记删自己的条目、manifest 清掉该工具的行；manifest 只是账本，不是探测的
// 唯一依据（用户手删配置后 status 要如实报未装）。

// Managed 是 managed.json 的文档结构。
type Managed struct {
	Version int            `json:"v"`
	Entries []ManagedEntry `json:"entries"`
}

// ManagedEntry 是一行记账：某工具在某文件里装有 lumen 条目。
type ManagedEntry struct {
	Tool        string `json:"tool"`
	File        string `json:"file"` // 绝对路径
	Kind        string `json:"kind"` // 配置格式族（Format）
	InstalledAt int64  `json:"installedAt"`
}

func managedPath(stateDir string) string {
	return filepath.Join(stateDir, "hooks", "managed.json")
}

// loadManaged 读 manifest；文件缺失或损坏都按空账本处理（安装器自愈，不因账本
// 坏了拒绝装/卸）。
func loadManaged(stateDir string) Managed {
	m := Managed{Version: 1}
	data, err := os.ReadFile(managedPath(stateDir))
	if err != nil || json.Unmarshal(data, &m) != nil || m.Version != 1 {
		return Managed{Version: 1}
	}
	return m
}

// saveManaged 原子落盘 manifest（目录不存在则创建；空 entries 也落，让卸载后
// 的账本显式为空）。
func saveManaged(stateDir string, m Managed) error {
	if err := os.MkdirAll(filepath.Join(stateDir, "hooks"), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(managedPath(stateDir), append(data, '\n'), 0o644)
}

// ReadManaged 读安装 manifest（loadManaged 的导出形态，uiconsole 的展示用）：
// 文件缺失或损坏都按空账本处理。
func ReadManaged(stateDir string) Managed { return loadManaged(stateDir) }

// manifestHas 报告 manifest 里是否已有该工具的行。
func manifestHas(stateDir, tool string) bool {
	m := loadManaged(stateDir)
	for _, e := range m.Entries {
		if e.Tool == tool {
			return true
		}
	}
	return false
}

// recordManifest 把该工具的行重写为 files（去重、按路径排序）。已存在的
// (tool,file) 行保留原 InstalledAt——unchanged 的重装不重写 manifest。
func recordManifest(stateDir, tool string, kind Format, files []string) error {
	m := loadManaged(stateDir)
	kept := make([]ManagedEntry, 0, len(m.Entries))
	prev := map[string]ManagedEntry{}
	for _, e := range m.Entries {
		if e.Tool != tool {
			kept = append(kept, e)
			continue
		}
		prev[e.File] = e // 同工具旧行：同文件同格式则沿用其时间戳
	}
	uniq := map[string]bool{}
	for _, f := range files {
		if f == "" || uniq[f] {
			continue
		}
		uniq[f] = true
		at := time.Now().UnixMilli()
		if old, ok := prev[f]; ok && old.Kind == string(kind) {
			at = old.InstalledAt
		}
		kept = append(kept, ManagedEntry{Tool: tool, File: f, Kind: string(kind), InstalledAt: at})
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].Tool != kept[j].Tool {
			return kept[i].Tool < kept[j].Tool
		}
		return kept[i].File < kept[j].File
	})
	next := Managed{Version: 1, Entries: kept}
	if managedJSONEq(m, next) {
		return nil
	}
	return saveManaged(stateDir, next)
}

// clearManifest 去掉该工具的全部行（卸载收尾）。
func clearManifest(stateDir, tool string) error {
	m := loadManaged(stateDir)
	kept := make([]ManagedEntry, 0, len(m.Entries))
	for _, e := range m.Entries {
		if e.Tool != tool {
			kept = append(kept, e)
		}
	}
	next := Managed{Version: 1, Entries: kept}
	if managedJSONEq(m, next) {
		return nil
	}
	return saveManaged(stateDir, next)
}

// managedJSONEq 比较两份账本是否语义相同（避免重复安装反复重写 managed.json 的
// mtime）。
func managedJSONEq(a, b Managed) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}
