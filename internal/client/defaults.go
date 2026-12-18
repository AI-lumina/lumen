// 客户端默认配置：默认服务器地址不再编进二进制，而是读可编辑的 defaults.json。
// 查找顺序（先找到先用）：
//
//  1. 环境变量 LUMEN_DEFAULT_HOST（显式覆盖）；
//  2. 设备配置目录（LUMEN_CONFIG_DIR 或系统配置目录/lumen）下的 defaults.json —
//     用户级覆盖，换服务器时改这里，不影响安装包；
//  3. 可执行文件旁边的 defaults.json — 发行包自带的默认值（本地包是本机
//     127.0.0.1:3000，服务器包是团队服务器地址）；
//  4. macOS .app Bundle 同级目录的 defaults.json，其次 .app/Contents/Resources/defaults.json；
//  5. 都没有 → 空串，登录页 / 引导流程回退为手填。
//
// 文件格式：{"serverURL":"https://lumen.example.com"}；解析失败按「没有」处理，
// 绝不 panic，也不让一个坏文件阻塞登录。
package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const defaultsFileName = "defaults.json"

// 测试注入点：真实实现是 os.Executable / configDir。
var (
	executablePath  = os.Executable
	configDirectory = configDir
)

// DefaultServerURL 返回本机配置的默认服务器地址；都没有时返回空串（调用方
// 回退到交互式输入）。
func DefaultServerURL() string {
	if v := strings.TrimSpace(os.Getenv("LUMEN_DEFAULT_HOST")); v != "" {
		return v
	}
	cfgDir, _ := configDirectory()
	exe, _ := executablePath()
	for _, p := range defaultsCandidatePaths(cfgDir, exe) {
		if u := readServerURLFile(p); u != "" {
			return u
		}
	}
	return ""
}

// defaultsCandidatePaths 按优先级返回 defaults.json 的候选文件路径（不含环境变量）。
func defaultsCandidatePaths(cfgDir, exePath string) []string {
	var paths []string
	seen := map[string]struct{}{}
	add := func(p string) {
		p = filepath.Clean(p)
		if p == "" || p == "." {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}
	if strings.TrimSpace(cfgDir) != "" {
		add(filepath.Join(cfgDir, defaultsFileName))
	}
	if strings.TrimSpace(exePath) != "" {
		add(filepath.Join(filepath.Dir(exePath), defaultsFileName))
		if bundleRoot, ok := macAppBundleRoot(exePath); ok {
			add(filepath.Join(filepath.Dir(bundleRoot), defaultsFileName))
			add(filepath.Join(bundleRoot, "Contents", "Resources", defaultsFileName))
		}
	}
	return paths
}

// macAppBundleRoot 判断 exePath 是否位于 <dir>/<Name>.app/Contents/MacOS/<bin> 结构下，
// 命中时返回 <dir>/<Name>.app 的清理路径。
func macAppBundleRoot(exePath string) (string, bool) {
	cleaned := filepath.Clean(exePath)
	macOSDir := filepath.Dir(cleaned)
	if !strings.EqualFold(filepath.Base(macOSDir), "MacOS") {
		return "", false
	}
	contentsDir := filepath.Dir(macOSDir)
	if !strings.EqualFold(filepath.Base(contentsDir), "Contents") {
		return "", false
	}
	bundleRoot := filepath.Dir(contentsDir)
	base := filepath.Base(bundleRoot)
	if len(base) <= len(".app") || !strings.EqualFold(filepath.Ext(base), ".app") {
		return "", false
	}
	return bundleRoot, true
}

// readServerURLFile 读一个 defaults.json；文件不存在 / 解析失败 / serverURL 为
// 空都返回空串。
func readServerURLFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return parseDefaults(data)
}

// parseDefaults 从 JSON 原文提取 serverURL；任何问题返回空串。
func parseDefaults(data []byte) string {
	var d struct {
		ServerURL string `json:"serverURL"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return ""
	}
	return strings.TrimSpace(d.ServerURL)
}
