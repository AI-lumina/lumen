// skill 打包（阶段二设计 §4）：检出目录按 prepareSkill 同款 walk（排除规则
// 同源）→ 逐文件 redact（安装时闸门，P8：git 成为发布路径后闸门必须在这里，
// 命中即 blocked，不回显值）→ 规范 tar.gz。产物直接喂 library.InstallFromContent，
// InspectArchive / 冲突检查 / 落地 / 记账一行不改。
package reconcile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"lumen/internal/redact"
	"lumen/internal/share"
)

// maxPackageBytes 与 prepare 的 25MB 上限对齐：解包端（InspectArchive）的上限
// 是 20MB，超出必然装不上，提前给出可行动的失败。
const maxPackageBytes = 25 << 20

// BlockedError 打包被敏感内容阻断。Detail 只有文件与行号，绝不含命中值
// （redact.MatchFileBytes 的约定——明细会展示给用户并写日志）。
type BlockedError struct{ Detail string }

func (e *BlockedError) Error() string { return "blocked: " + e.Detail }

// packageSkill 把一个 skill 条目打成归档与版本定义。oldVersion 是账本里的旧
// 版本（新条目传 0）：返回的 Version = oldVersion+1；同内容不涨版本的语义由
// 调用方（Reconcile）负责改回。ContentSHA 与分享 prepareSkill 产物同源：同样
// 的文件集必得同样的清单指纹。
func packageSkill(entry SkillEntry, oldVersion int) (share.ShareVersion, []byte, error) {
	files := map[string][]byte{}
	exec := map[string]bool{}
	var total int64
	err := filepath.WalkDir(entry.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == entry.Dir {
			return nil
		}
		rel, rerr := filepath.Rel(entry.Dir, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if share.SkillExcluded(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s：链接条目（仓库里不要放链接）", rel)
		}
		if d.IsDir() {
			return nil
		}
		body, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		// 安装时闸门（设计 §1，P8）：命中敏感内容 → blocked，绝不落地。
		if hits := redact.MatchFileBytes(rel, body); len(hits) > 0 {
			parts := make([]string, 0, len(hits))
			for _, h := range hits {
				parts = append(parts, fmt.Sprintf("%s:%d", rel, h.Line))
			}
			return &BlockedError{Detail: strings.Join(parts, ", ")}
		}
		total += int64(len(body))
		if total > maxPackageBytes {
			return fmt.Errorf("skill 内容共 %d 字节，超过 %d 字节上限", total, maxPackageBytes)
		}
		files[rel] = body
		exec[rel] = isExecutableFile(d)
		return nil
	})
	if err != nil {
		return share.ShareVersion{}, nil, err
	}
	if len(files) == 0 {
		return share.ShareVersion{}, nil, errors.New("skill 目录为空")
	}
	// manifest 从文件集构造（与扫描/prepare 同源）：sha、大小、可执行位。
	// 名字一律取条目名（目录名），frontmatter 只给描述——与 prepareSkill 同规，
	// ContentSHA 只覆盖文件集，与名字/描述无关。
	var manifest share.SkillManifest
	for rel, body := range files {
		manifest.Files = append(manifest.Files, share.SkillFile{
			Path: rel, SHA256: shaHex(body), Size: int64(len(body)), Executable: exec[rel],
		})
	}
	slices.SortFunc(manifest.Files, func(a, b share.SkillFile) int {
		return strings.Compare(a.Path, b.Path)
	})
	manifest.Name = entry.Name
	manifest.Description = share.ClipDescription(entry.Description)
	archive, err := share.BuildArchive(files, exec)
	if err != nil {
		return share.ShareVersion{}, nil, err
	}
	if len(archive) > share.MaxArchiveBytes {
		return share.ShareVersion{}, nil, fmt.Errorf("归档 %d 字节超过安装上限 %d", len(archive), share.MaxArchiveBytes)
	}
	defJSON, err := json.Marshal(manifest)
	if err != nil {
		return share.ShareVersion{}, nil, err
	}
	return share.ShareVersion{
		Kind:       share.KindSkill,
		Name:       entry.Name,
		Version:    oldVersion + 1,
		ContentSHA: manifest.ContentSHA(),
		ArchiveSHA: shaHex(archive),
		Definition: string(defJSON),
		Secrets:    []string{},
		Size:       int64(len(archive)),
	}, archive, nil
}

func shaHex(b []byte) string {
	// share 的 sha256Hex 不导出；与 internal/library 的 shaHexOf 同款等价实现。
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// isExecutableFile 是可执行位判定，与扫描端（library.isExecutable）同源：
// Windows 没有 mode，按扩展名推断。
func isExecutableFile(d os.DirEntry) bool {
	if runtime.GOOS == "windows" {
		return share.ExecutableByExt(d.Name())
	}
	info, err := d.Info()
	return err == nil && info.Mode().Perm()&0o111 != 0
}
