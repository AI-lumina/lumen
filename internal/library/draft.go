// prepare 指令的执行（设计文档 §7.3）：按 item_key 定位本机内容，打包成草稿
// 并上传。密钥命中时阻断（failed），绝不上传命中内容。
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"lumen/internal/agentcfg"
	"lumen/internal/client"
	"lumen/internal/redact"
	"lumen/internal/share"
)

// runPrepare 执行一条 prepare 指令，返回（结果状态, 给用户看的明细）。
// err 非 nil 表示本轮环境级失败（如目录读不了），不回报，下一轮重试。
func (s *Syncer) runPrepare(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	switch {
	case job.Kind != "prepare":
		return "", "", fmt.Errorf("runPrepare got job kind %q", job.Kind)
	case strings.ContainsRune(job.ItemKey, 0):
		return "", "", fmt.Errorf("bad item_key")
	}
	if strings.HasPrefix(job.ItemKey, "mcp/") {
		return s.prepareMCP(ctx, job, agents)
	}
	return s.prepareSkill(ctx, job, agents)
}

// prepareSkill 打包一个 skill 目录：读文件（排除规则与扫描同源）→ 逐文件
// redact 阻断 → 规范 tar.gz → 上传草稿。
func (s *Syncer) prepareSkill(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	files := map[string][]byte{}
	exec := map[string]bool{}
	err := filepath.WalkDir(job.ItemKey, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == job.ItemKey {
			return nil
		}
		rel, rerr := filepath.Rel(job.ItemKey, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if share.SkillExcluded(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s：链接条目", rel)
		}
		if d.IsDir() {
			return nil
		}
		body, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if hits := redact.MatchFileBytes(rel, body); len(hits) > 0 {
			parts := make([]string, 0, len(hits))
			for _, h := range hits {
				parts = append(parts, fmt.Sprintf("%s:%d", rel, h.Line))
			}
			return blockedErr{strings.Join(parts, ", ")}
		}
		files[rel] = body
		exec[rel] = isExecutable(d)
		return nil
	})
	var blocked blockedErr
	if err != nil {
		if errors.As(err, &blocked) {
			return "failed", "命中敏感内容：" + blocked.detail, nil
		}
		return "", "", err
	}
	if len(files) == 0 {
		return "", "", fmt.Errorf("目录为空：%s", job.ItemKey)
	}
	// manifest 从文件集构造（与扫描同源）：sha、大小、可执行位；SKILL.md 的
	// frontmatter 给名字与描述
	var manifest share.SkillManifest
	for rel := range files {
		manifest.Files = append(manifest.Files, share.SkillFile{
			Path: rel, SHA256: shaHexOf(files[rel]), Size: int64(len(files[rel])),
			Executable: exec[rel],
		})
	}
	sortManifestFiles(manifest.Files)
	manifest.Name = filepath.Base(strings.TrimSuffix(job.ItemKey, "/"))
	if body, ok := files["SKILL.md"]; ok {
		n, desc := share.ParseFrontmatter(body)
		if n != "" {
			manifest.Name = n
		}
		manifest.Description = share.ClipDescription(desc)
	}
	if !share.ValidName(manifest.Name) {
		return "failed", "目录名不能用于分享（先在本机改名）：" + manifest.Name, nil
	}
	archive, err := share.BuildArchive(files, exec)
	if err != nil {
		return "", "", err
	}
	definition, err := json.Marshal(manifest)
	if err != nil {
		return "", "", err
	}
	fields := map[string]string{
		"kind":       share.KindSkill,
		"name":       manifest.Name,
		"contentSha": manifest.ContentSHA(),
		"definition": string(definition),
		"secrets":    "[]",
		"size":       fmt.Sprint(manifest.TotalSize()),
		"fileCount":  fmt.Sprint(len(manifest.Files)),
		"archiveSha": shaHexOf(archive),
	}
	if err := client.UploadDraft(ctx, s.cfg.ServerURL, s.cfg.Token, job.DraftID, fields, archive); err != nil {
		return "", "", err
	}
	return "ok", "", nil
}

// blockedErr 是打包被敏感内容阻断：detail 只有文件与行号，绝不含命中值
// （redact.MatchFileBytes 的约定——明细会展示给用户并存服务端）。
type blockedErr struct{ detail string }

func (e blockedErr) Error() string { return "blocked: " + e.detail }

// sortManifestFiles 按路径排序文件清单，保证 definition 的字节稳定。
func sortManifestFiles(files []share.SkillFile) {
	for i := 1; i < len(files); i++ {
		for j := i; j > 0 && files[j].Path < files[j-1].Path; j-- {
			files[j], files[j-1] = files[j-1], files[j]
		}
	}
}

// prepareMCP 打包一个 MCP 条目：读原始定义 → 提取密钥槽 → leftover 阻断 → 上传。
// item_key = <agent>/<name>；从该 agent 的配置读出的是原始值版本。
func (s *Syncer) prepareMCP(ctx context.Context, job share.Job, agents agentcfg.Config) (string, string, error) {
	agent, name, found := strings.Cut(strings.TrimPrefix(job.ItemKey, "mcp/"), "/")
	if !found {
		return "", "", fmt.Errorf("bad mcp item_key %q", job.ItemKey)
	}
	specs, err := agents.ReadMCP(agent)
	if err != nil {
		return "", "", err
	}
	var raw *share.MCPSpec
	for i := range specs {
		if specs[i].Name == name {
			raw = &specs[i]
			break
		}
	}
	if raw == nil {
		return "", "", fmt.Errorf("mcp %s not found in %s config", name, agent)
	}
	masked, slots, leftover := share.ExtractSecrets(*raw, redact.ContainsSecret)
	if len(leftover) > 0 {
		return "failed", "有像密钥的值没有规则能变成槽：" + strings.Join(leftover, "; "), nil
	}
	definition, err := masked.Canonical()
	if err != nil {
		return "", "", err
	}
	slotsJSON, err := json.Marshal(slots)
	if err != nil {
		return "", "", err
	}
	fields := map[string]string{
		"kind":       share.KindMCP,
		"name":       name,
		"contentSha": masked.ContentSHA(),
		"definition": string(definition),
		"secrets":    string(slotsJSON),
	}
	if err := client.UploadDraft(ctx, s.cfg.ServerURL, s.cfg.Token, job.DraftID, fields, nil); err != nil {
		return "", "", err
	}
	return "ok", "", nil
}

func shaHexOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
