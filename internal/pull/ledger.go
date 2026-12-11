package pull

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// 同步账本：<状态目录>/pull-ledger.json。记「哪条会话以哪个版本同步成了哪个线程」——
// 幂等（同版本不重写）与界面上的「已同步」状态都靠它。不进 state.db：那个库被壳
// 长期打开着，且注销时会清 kv；本机有没有这份会话与登录身份无关。
const (
	ledgerName = "pull-ledger.json"
	ledgerMax  = 200
)

type ledgerEntry struct {
	Host         string `json:"host"`
	TranscriptID string `json:"transcriptId"` // 会话行 id
	Sha256       string `json:"sha256"`       // 同步时平台上的版本
	ThreadID     string `json:"threadId"`
	Path         string `json:"path"`
	Cwd          string `json:"cwd"`
	SyncedAt     string `json:"syncedAt"`
}

func ledgerPath(stateDir string) string { return filepath.Join(stateDir, ledgerName) }

// loadLedger 读账本；不存在或内容坏了都按空账本处理（最坏后果是重复写一个文件）。
func loadLedger(stateDir string) []ledgerEntry {
	data, err := os.ReadFile(ledgerPath(stateDir))
	if err != nil {
		return nil
	}
	var entries []ledgerEntry
	if json.Unmarshal(data, &entries) != nil {
		return nil
	}
	return entries
}

// findLedger 按（服务器, 会话行 id）找记录。
func findLedger(entries []ledgerEntry, host, transcriptID string) *ledgerEntry {
	for i := range entries {
		if entries[i].Host == host && entries[i].TranscriptID == transcriptID {
			return &entries[i]
		}
	}
	return nil
}

// upsertLedger 把记录放到最前，同一个（服务器, 会话行 id）的旧记录丢掉，整体截到上限。
func upsertLedger(entries []ledgerEntry, e ledgerEntry) []ledgerEntry {
	out := make([]ledgerEntry, 0, ledgerMax)
	out = append(out, e)
	for _, old := range entries {
		if len(out) >= ledgerMax {
			break
		}
		if old.Host == e.Host && old.TranscriptID == e.TranscriptID {
			continue
		}
		out = append(out, old)
	}
	return out
}

// saveLedger 先写临时文件再改名；stateDir 不存在就建（只跑过 CLI 的机器上可能还没有）。
func saveLedger(stateDir string, entries []ledgerEntry) error {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	path := ledgerPath(stateDir)
	if err := os.WriteFile(path+".tmp", data, 0o644); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
