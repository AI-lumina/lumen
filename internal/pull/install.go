package pull

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// MaxRolloutBytes 是重建结果的体积上限。正常会话几 MB 以内；超限说明源头异常，直接
// 拒绝而不是写一个 Codex 也读不动的文件。是变量：测试调小它。
var MaxRolloutBytes = 64 << 20

// NewThreadID 生成新线程 id（随机 UUIDv4）。不复用原作者的会话 id：同步出来的是
// 本机的一条新会话。
func NewThreadID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return hex.EncodeToString(b[0:4]) + "-" + hex.EncodeToString(b[4:6]) + "-" +
		hex.EncodeToString(b[6:8]) + "-" + hex.EncodeToString(b[8:10]) + "-" + hex.EncodeToString(b[10:16])
}

// ReadModelProvider 读 <codexHome>/config.toml 根表的 model_provider。会话元数据里的
// provider 会被 Codex 原样使用，必须是同步者自己配的那个（缺它 resume 直接报
// modelProviderNotConfigured）。文件不存在、读不懂或没配都用 "openai"。
func ReadModelProvider(codexHome string) string {
	const fallback = "openai"
	data, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return fallback
	}
	var cfg struct {
		ModelProvider string `toml:"model_provider"`
	}
	if toml.Unmarshal(data, &cfg) != nil {
		return fallback
	}
	if v := strings.TrimSpace(cfg.ModelProvider); v != "" {
		return v
	}
	return fallback
}

// validateDir 校验同步时选的工作目录并返回规范化后的路径。接受 ~ 开头的路径（用
// 当前用户家目录展开），其余必须是绝对路径；必须是已存在的目录。Codex 自己不校验
// cwd 是否存在——不在这里拦，用户一续聊就落在一个不存在的目录里。
func validateDir(raw, home string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", fail(http.StatusBadRequest, CodeDirNotFound, "目录不能为空")
	}
	if expanded, ok := expandHome(p, home); ok {
		p = expanded
	}
	if !filepath.IsAbs(p) {
		return "", fail(http.StatusBadRequest, CodeDirNotFound, "目录必须是绝对路径："+p)
	}
	p = filepath.Clean(p)
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		return "", fail(http.StatusBadRequest, CodeDirNotFound, "目录不存在："+p)
	}
	return p, nil
}

// expandHome 把 ~/x 展开成 <home>/x；不是 ~ 开头或没有家目录时 ok=false。
func expandHome(p, home string) (string, bool) {
	if home == "" || (p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`)) {
		return "", false
	}
	return filepath.Join(home, filepath.FromSlash(strings.TrimLeft(p[1:], `/\`))), true
}

// rolloutPath 算落点：<codexHome>/sessions/<YYYY>/<MM>/<DD>/rollout-<YYYY-MM-DDTHH-MM-SS>-<线程 id>.jsonl。
// 日期时间取会话起始时间在 loc（本地时区）的表示——与 Codex 自己写文件的做法一致
// （precompute_new_rollout_path 用 now_local）。loc 由调用方传，测试才不依赖机器时区。
func rolloutPath(codexHome, threadID string, start time.Time, loc *time.Location) string {
	local := start.In(loc)
	name := "rollout-" + local.Format("2006-01-02T15-04-05") + "-" + threadID + ".jsonl"
	return filepath.Join(codexHome, "sessions", local.Format("2006"), local.Format("01"), local.Format("02"), name)
}

// writeAtomic 先写同目录的临时文件，落盘后改名到位；任何一步失败都删掉临时文件。
// 临时文件名不以 .jsonl 结尾，Codex 的扫描不会读到半截文件。
func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".lumen-tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }() // 改名成功后临时文件已不存在，这一下是空操作
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
