package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"lumen/internal/client"
	"lumen/internal/watcher"
)

// pruneBatch 是单次 prune 请求的 id 数上限（服务端限制 1000，留余量）。
const pruneBatch = 500

// cmdPruneCodex 实现 lumen prune-codex：扫描 Codex rollout（含 .zst 归档）找出
// subagent 线程的 session id，按批调用 POST /api/transcripts/prune 删除历史误采的行。
// 这些 subagent 线程不是用户会话，Codex 客户端的项目视图里也不显示。
func cmdPruneCodex(args []string) error {
	if len(args) != 0 {
		return errors.New("prune-codex 不接受参数")
	}
	host, token, err := client.LoadAuth()
	if err != nil {
		return errors.New("尚未登录，无法清理：请先运行 lumen login <服务器地址>")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("无法定位家目录：" + err.Error())
	}
	ids, err := watcher.CodexSubagentIDs(filepath.Join(home, ".codex"))
	if err != nil {
		return fmt.Errorf("扫描 Codex 会话失败：%w", err)
	}
	if len(ids) == 0 {
		fmt.Println("没有发现 Codex subagent 会话，无需清理")
		return nil
	}
	total := 0
	for start := 0; start < len(ids); start += pruneBatch {
		end := start + pruneBatch
		if end > len(ids) {
			end = len(ids)
		}
		n, err := pruneTranscripts(host, token, ids[start:end])
		if err != nil {
			return err
		}
		total += n
	}
	fmt.Printf("已清理 %d 个 Codex subagent 会话（共发现 %d 个）\n", total, len(ids))
	return nil
}

func pruneTranscripts(host, token string, ids []string) (int, error) {
	body, err := json.Marshal(map[string][]string{"transcriptIds": ids})
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest(http.MethodPost,
		strings.TrimRight(host, "/")+"/api/transcripts/prune", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("清理失败：HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var out struct {
		Deleted int64 `json:"deleted"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, fmt.Errorf("解析清理响应：%w", err)
	}
	return int(out.Deleted), nil
}
