package experts

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"lumen/internal/task"
)

const localManifestFile = ".lumen-expert.json"

// InstalledExpert 表示安装在用户本机独立隔离目录（<StateDir>/experts/<slug>/）的一位专家及其专属技能。
// 该目录完全独立于本机各 AI 工具的全局 skills 目录，确保专家专属技能不会与本机技能混淆。
type InstalledExpert struct {
	Slug        string             `json:"slug"`
	Dir         string             `json:"dir"`
	InstalledAt int64              `json:"installedAt"`
	Expert      task.CatalogExpert `json:"expert"`
}

// LocalStore 管理本机隔离专家目录。
type LocalStore struct {
	Root string
}

// NewLocalStore 构造本机隔离专家存储（通常位于 <StateDir>/experts）。
func NewLocalStore(root string) *LocalStore {
	return &LocalStore{Root: root}
}

// InstallFromTarGz 将 .tar.gz 专家压缩包（含角色设定、专家专属 skills/、rules/、references/、scripts/）
// 一步原子安装到本机独立目录 <Root>/<slug>/，不碰任何全局 skills 目录。
func (s *LocalStore) InstallFromTarGz(tgz []byte, fallbackName string) (*InstalledExpert, error) {
	parsed, err := ParseBundle(tgz, fallbackName)
	if err != nil {
		return nil, err
	}
	slug := task.NormalizeExpertSlug(parsed.Expert.Slug)
	if slug == "" {
		return nil, errors.New("无法确定专家 slug")
	}
	destDir := filepath.Join(s.Root, slug)
	if _, err := ExtractBundleToDir(tgz, destDir, fallbackName); err != nil {
		return nil, err
	}
	rec := InstalledExpert{
		Slug:        slug,
		Dir:         destDir,
		InstalledAt: time.Now().UnixMilli(),
		Expert:      parsed.Expert,
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(destDir, localManifestFile), b, 0o644); err != nil {
		return nil, err
	}
	return &rec, nil
}

// List 列出本机所有已安装的隔离专家（按安装时间倒序）。
func (s *LocalStore) List() ([]InstalledExpert, error) {
	if strings.TrimSpace(s.Root) == "" {
		return []InstalledExpert{}, nil
	}
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return []InstalledExpert{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]InstalledExpert, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		rec, err := s.readRecord(filepath.Join(s.Root, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].InstalledAt != out[j].InstalledAt {
			return out[i].InstalledAt > out[j].InstalledAt
		}
		return out[i].Slug < out[j].Slug
	})
	return out, nil
}

// Find 按 slug 或名称查找本机已安装的隔离专家。
func (s *LocalStore) Find(ref string) (*InstalledExpert, bool) {
	q := strings.TrimSpace(ref)
	if q == "" {
		return nil, false
	}
	qNorm := task.NormalizeExpertSlug(q)
	list, err := s.List()
	if err != nil {
		return nil, false
	}
	for i := range list {
		item := &list[i]
		if strings.EqualFold(item.Slug, q) ||
			(qNorm != "" && strings.EqualFold(item.Slug, qNorm)) ||
			strings.EqualFold(item.Expert.Name, q) {
			return item, true
		}
	}
	return nil, false
}

// ReadFile 按相对路径安全读取本机已安装专家目录内的文件（skills/、rules/、references/、agents/）。
func (s *LocalStore) ReadFile(ref, relPath string) ([]byte, error) {
	inst, ok := s.Find(ref)
	if !ok {
		return nil, os.ErrNotExist
	}
	clean, err := cleanBundleRelPath(relPath)
	if err != nil || clean == "" {
		return nil, errors.New("非法的包内文件路径")
	}
	full := filepath.Join(inst.Dir, filepath.FromSlash(clean))
	relCheck, err := filepath.Rel(inst.Dir, full)
	if err != nil || strings.HasPrefix(relCheck, "..") {
		return nil, errors.New("文件路径越界")
	}
	fi, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, errors.New("目标路径是目录而非文件")
	}
	if fi.Size() > MaxReadTextBytes {
		return nil, fmt.Errorf("文件过大（超过 %d KiB）", MaxReadTextBytes>>10)
	}
	return os.ReadFile(full)
}

// Uninstall 卸载本机已安装的隔离专家及其全部专属技能（整目录移除，零残留）。
func (s *LocalStore) Uninstall(slug string) error {
	norm := task.NormalizeExpertSlug(slug)
	if norm == "" {
		return errors.New("非法的专家 slug")
	}
	target := filepath.Join(s.Root, norm)
	relCheck, err := filepath.Rel(s.Root, target)
	if err != nil || strings.HasPrefix(relCheck, "..") || relCheck == "." {
		return errors.New("非法专家路径")
	}
	if _, err := os.Stat(target); errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	return os.RemoveAll(target)
}

func (s *LocalStore) readRecord(dir string) (*InstalledExpert, error) {
	b, err := os.ReadFile(filepath.Join(dir, localManifestFile))
	if err != nil {
		return nil, err
	}
	var rec InstalledExpert
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, err
	}
	rec.Dir = dir
	if rec.Slug == "" {
		rec.Slug = filepath.Base(dir)
	}
	return &rec, nil
}
