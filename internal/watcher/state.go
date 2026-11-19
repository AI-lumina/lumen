// Package watcher 实现会话采集端：文件发现、去抖状态机、本地状态存储、
// 上传客户端与 commit 回读。语义对照 agentlogs fork 的 watch-state.ts / watch.ts。
package watcher

import "fmt"

// Action 是状态机每轮对单个文件给出的动作。
type Action int

const (
	Record       Action = iota // 首见：记录状态，本轮不上传
	Reset                      // 文件变动：清零稳定轮数，重新去抖
	Wait                       // 未达稳定轮数：继续等待
	SkipUploaded               // 已达稳定且指纹与上次上传一致：跳过
	Ready                      // 达稳且有新内容：可以解析上传
)

// FileState 是单个会话文件的去抖状态。
type FileState struct {
	MtimeMs      int64
	Size         int64
	StableRounds int
}

// Decision 是状态机决策：动作 + 本轮之后的新状态。
type Decision struct {
	Action Action
	State  FileState
}

// StableRounds 是文件必须保持相同 mtime/size 的轮数，达到后才视为写入完成。
const StableRounds = 2

// Fingerprint 是上传后持久化的文件指纹（"mtimeMs:size"），用于跨重启跳过未变化文件。
func Fingerprint(s FileState) string {
	return fmt.Sprintf("%d:%d", s.MtimeMs, s.Size)
}

// DecideFileAction 决定本轮对文件的动作：首见记录；任何变动清零去抖；
// 未变化则累计稳定轮数，达稳后若指纹与上次上传一致则跳过，否则就绪可传。
func DecideFileAction(prev *FileState, cur FileState, persistedFp string) Decision {
	if prev == nil {
		return Decision{Record, cur}
	}
	if prev.MtimeMs != cur.MtimeMs || prev.Size != cur.Size {
		cur.StableRounds = 0
		return Decision{Reset, cur}
	}
	cur.StableRounds = prev.StableRounds + 1
	if cur.StableRounds < StableRounds {
		return Decision{Wait, cur}
	}
	if persistedFp == Fingerprint(cur) {
		return Decision{SkipUploaded, cur}
	}
	return Decision{Ready, cur}
}
