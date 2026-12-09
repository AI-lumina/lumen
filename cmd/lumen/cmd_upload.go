package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lumen/internal/redact"
	"lumen/internal/transcript"
	"lumen/internal/transcript/claudecode"
	"lumen/internal/transcript/codex"
	"lumen/internal/watcher"
)

// cmdUpload 实现 lumen upload <file>：手动上传单个会话文件
// （按路径判定来源 → 转换 → 脱敏 → /api/ingest）。
func cmdUpload(args []string) error {
	if len(args) != 1 {
		return errors.New("用法：lumen upload <会话文件路径>")
	}
	path := args[0]

	src, err := detectSource(path)
	if err != nil {
		return err
	}
	host, token, err := requireAuth()
	if err != nil {
		return err
	}

	data, err := readForUpload(src, path)
	if err != nil {
		return err
	}
	converted, err := convertBySource(src, data)
	if err != nil {
		return fmt.Errorf("转换失败：%v", err)
	}
	tr := converted.Transcript
	redact.Redact(tr)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := watcher.Upload(ctx, host, token, tr, converted.Blobs)
	if err != nil {
		return fmt.Errorf("上传失败：%v", err)
	}

	fmt.Printf("上传成功：id=%s status=%s\n查看：%s/t/%s\n",
		res.ID, res.Status, strings.TrimRight(host, "/"), res.ID)
	return nil
}

// readForUpload 读出要上传的原文。Codex 的会话可能分散在多个 rollout 段（含 .zst
// 归档）：按整线程读，只传一段会把服务端那条完整记录覆盖成残缺的。
func readForUpload(src transcript.Source, path string) ([]byte, error) {
	if src == transcript.SourceCodex {
		segs, err := watcher.CodexThreadFiles(path)
		if err != nil {
			return nil, err
		}
		return watcher.ReadCodexSegments(segs)
	}
	return os.ReadFile(path)
}

// convertBySource 按来源分发到对应解析器（含图片 blob 提取）。
func convertBySource(src transcript.Source, data []byte) (*transcript.ConversionResult, error) {
	switch src {
	case transcript.SourceCodex:
		return codex.Convert(data, codex.Options{})
	case transcript.SourceClaudeCode:
		return claudecode.Convert(data, claudecode.Options{})
	default:
		return nil, fmt.Errorf("未知来源 %q", src)
	}
}

// detectSource 按文件路径判定来源：含 .codex + sessions → Codex；
// 含 .claude + projects → Claude Code；其余报错。
func detectSource(path string) (transcript.Source, error) {
	p := strings.ToLower(filepath.ToSlash(path))
	switch {
	case strings.Contains(p, ".codex") && strings.Contains(p, "sessions"):
		return transcript.SourceCodex, nil
	case strings.Contains(p, ".claude") && strings.Contains(p, "projects"):
		return transcript.SourceClaudeCode, nil
	}
	return "", errors.New("无法识别来源：路径需位于 .codex/sessions/（Codex）或 .claude/projects/（Claude Code）之下")
}
