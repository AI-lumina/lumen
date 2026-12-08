package hookcap

// 安装器（设计 §8）：`lumen hooks install|remove|status` 背后的写入逻辑。
//
// 铁律（约束 7）的落点：这里是「写用户 agent 配置」的第二处显式入口（第一处是
// 分享 S3 的 agentcfg 写入面）——只能由用户亲手跑 `lumen hooks install` 驱动，
// 只动带 lumen hook 标记的自己的条目，经 manifest（managed.go）记账，卸载幂等。
//
// 探针纪律：所有路径来自 InstallOpts（UserHome/LookupEnv/StateDir），Detect
// 不通过绝不创建任何目录；测试全部注入路径，不碰真实家目录。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"lumen/internal/configedit"
)

// InstallOpts 全部注入：生产由 cmd 层给真实值，测试给临时目录。
type InstallOpts struct {
	// LumenPath 是写进各工具配置的 lumen 可执行文件路径（`lumen install` 的
	// 稳定路径）。识别标记要求文件名以 lumen 或 lumen.exe 结尾。
	LumenPath string
	// UserHome 是用户家目录（HomeEnv 未顶替时的探测与落点根）。
	UserHome string
	// LookupEnv 环境变量查询；nil 用 os.Getenv。GOOS 注入可在任意平台模拟
	// windows/posix 命令形态（tools.go homeRoot 同一约定）。
	LookupEnv func(string) string
	// StateDir 是 lumen 状态目录：manifest、dsh 的 hooks.json 落这里。
	StateDir string
}

func (o InstallOpts) lookupEnv(key string) string {
	if o.LookupEnv != nil {
		return o.LookupEnv(key)
	}
	return os.Getenv(key)
}

// isWindowsGOOS 判定目标平台形态：GOOS 注入优先（测试确定性），否则真实
// runtime.GOOS。
func (o InstallOpts) isWindowsGOOS() bool {
	if v := strings.TrimSpace(o.lookupEnv("GOOS")); v != "" {
		return v == "windows"
	}
	return runtime.GOOS == "windows"
}

// InstallStatus 是一次安装的结果状态。
type InstallStatus string

const (
	StatusInstalled    InstallStatus = "installed"     // 本轮写了条目（或首次记账）
	StatusUnchanged    InstallStatus = "unchanged"     // 已装且条目与期望一致，无操作
	StatusNotInstalled InstallStatus = "not_installed" // 工具家目录不存在（绝不创建）
	StatusUnsupported  InstallStatus = "unsupported"   // 该工具没有 hook 面（Format none）
)

// InstallResult 是一次 Install 的结果。
type InstallResult struct {
	Status     InstallStatus
	NeedsTrust bool // codex 信任门：条目已写入，但 Codex 只跑 trusted_hash 匹配的 hook，需用户重新信任
	Files      []string
}

// HookState 是 status 子命令的四态输出。
type HookState string

const (
	HookInstalled    HookState = "installed"     // 已装
	HookNotInstalled HookState = "not-installed" // 未安装（工具不在本机，或在本机但没装条目）
	HookNoSurface    HookState = "no-surface"    // 无 hook 面（trae/trae-cn）
	HookUnknownTool  HookState = "unknown-tool"  // 未装（工具不存在）——cmd 层按 Get 失败判定
)

// hookCmdMarker 识别 lumen 写入的 hook 命令：二进制名以 lumen 开头（可带 -后缀
// 变体，如桌面窗口构建的 lumen-wails.exe；发行包固定命名 lumen / lumen.exe），
// 后随任意引号与 bash -lc 的转义，紧跟 ` hook ` 子命令。设计 §5.2 的「条目前缀
// 标记」：卸载只删匹配它的条目，他人条目一字不动。
//
// 历史教训（2026-12-06 桌面 GUI 冒烟抓到）：标记原本只认 lumen / lumen.exe，
// wails 构建装出来的条目自己认不出——状态永远「未安装」，卸载也删不掉。
var hookCmdMarker = regexp.MustCompile(`lumen(?:-[\w.]+)?(?:\.exe)?[\\"']*\s+hook\s`)

func isLumenCommand(cmd string) bool {
	return hookCmdMarker.MatchString(cmd)
}

// ─── 命令形态（设计 §7：安装器写的就是调用 `lumen hook` 的命令）────────────
//
// 四个安装事件统一用 Claude PascalCase 名作 <event> 参数：接收器的
// NormalizeKind 对大小写与分隔符都不敏感。

var installEvents = []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "Stop"}

// posixCommand 是 bash -lc 包裹的 fail-open 形态（claude/kiro 族宿主惯例）：
// 单引号包路径（空格安全、反斜杠字面量），stderr 丢弃，退出码恒 0。
func posixCommand(lumenPath, event, tool string) string {
	return fmt.Sprintf(`bash -lc "'%s' hook %s --tool %s 2>/dev/null" || true`, lumenPath, event, tool)
}

// powershellCommand 是 PowerShell 形态（cursor 的 Windows 形、copilot 的
// powershell 字段）：调用操作符 & 兼容带空格路径。
func powershellCommand(lumenPath, event, tool string) string {
	return fmt.Sprintf(`& '%s' hook %s --tool %s 2>$null; exit 0`, lumenPath, event, tool)
}

// cmdCommand 是 codex 族 commandWindows 的 cmd.exe 形态：/s 剥外层引号后执行
// 「"路径" hook ...」，2>nul 丢 stderr，exit /b 0 兜底退出码。
func cmdCommand(lumenPath, event, tool string) string {
	return fmt.Sprintf(`cmd.exe /d /s /c ""%s" hook %s --tool %s 2>nul & exit /b 0"`, lumenPath, event, tool)
}

// plainCommand 是直跑形态（dsh 沙盒内、agy 的 sh -c / cmd /c）。
func plainCommand(lumenPath, event, tool string) string {
	return fmt.Sprintf(`"%s" hook %s --tool %s`, lumenPath, event, tool)
}

// ─── Install / Remove / State ─────────────────────────────────────────────

// Install 按 spec.Format 分派写入。探测不通过返回 not_installed 且绝不创建
// 目录；幂等：条目已在且与期望一致 → unchanged。
func Install(tool ToolSpec, opts InstallOpts) (InstallResult, error) {
	if tool.ID == "" {
		return InstallResult{}, errors.New("install: 必须给工具 id（描述表里的 kebab id）")
	}
	c, err := newCtx(tool, opts)
	if err != nil {
		return InstallResult{Status: StatusUnsupported}, nil // Format none：无 hook 面
	}
	if !c.spec.Detect(c.home) {
		return InstallResult{Status: StatusNotInstalled}, nil
	}
	// 先记安装前的账面状态：unchanged = 条目已在且内容一致、账本里也有行
	// （账本丢了要重新记账，这时报 installed 而不是 unchanged）。
	hadEntry := manifestHas(opts.StateDir, tool.ID)
	changed, files, needsTrust, err := c.install()
	if err != nil {
		return InstallResult{}, err
	}
	if err := recordManifest(opts.StateDir, tool.ID, tool.Format, files); err != nil {
		return InstallResult{}, err
	}
	status := StatusInstalled
	if !changed && hadEntry {
		status = StatusUnchanged
	}
	return InstallResult{Status: status, NeedsTrust: needsTrust, Files: files}, nil
}

// Remove 卸载该工具的 lumen 条目：合并类按标记删自己的、保他人；生成文件族整
// 文件删除（带 lumen 标记才删）；随后清掉 manifest 里该工具的行。返回是否确实
// 动了任何文件。幂等：重复 Remove 返回 false。
func Remove(tool ToolSpec, opts InstallOpts) (bool, error) {
	if tool.ID == "" {
		return false, errors.New("remove: 必须给工具 id（描述表里的 kebab id）")
	}
	c, err := newCtx(tool, opts)
	if err != nil {
		return false, nil // Format none：无 hook 面
	}
	removed, _, err := c.remove()
	if err != nil {
		return removed, err
	}
	if err := clearManifest(opts.StateDir, tool.ID); err != nil {
		return removed, err
	}
	return removed, nil
}

// State 是 status 的单工具判定（不写任何文件）。
func State(tool ToolSpec, opts InstallOpts) (HookState, error) {
	if tool.ID == "" || tool.Format == FormatNone {
		return HookNoSurface, nil
	}
	c, err := newCtx(tool, opts)
	if err != nil {
		return HookNoSurface, nil
	}
	if !c.spec.Detect(c.home) {
		return HookNotInstalled, nil
	}
	ok, err := c.hasOwn()
	if err != nil {
		return "", err
	}
	if ok {
		return HookInstalled, nil
	}
	return HookNotInstalled, nil
}

// newCtx 校验工具行并解析家目录。未知工具 / 无 hook 面返回错误（调用方按各自
// 语义转成状态）。
func newCtx(tool ToolSpec, opts InstallOpts) (installCtx, error) {
	if tool.ID == "" || tool.Format == FormatNone {
		return installCtx{}, fmt.Errorf("工具 %q 没有 hook 安装面", tool.ID)
	}
	return installCtx{
		spec: tool,
		opts: opts,
		home: tool.homeRoot(opts.UserHome, opts.lookupEnv),
		win:  opts.isWindowsGOOS(),
	}, nil
}

type installCtx struct {
	spec ToolSpec
	opts InstallOpts
	home string // 工具家目录（HomeEnv 顶替后的）
	win  bool   // 目标平台是 windows 形态
}

func (c installCtx) install() (changed bool, files []string, needsTrust bool, err error) {
	switch c.spec.Format {
	case FormatClaudeSettings:
		build := func(event string) any { return claudeEntry(posixCommand(c.opts.LumenPath, event, c.spec.ID)) }
		changed, files, err = c.installTableDoc(c.claudeSettingsPath(), build, claudeGroupIsOurs, emptyDoc, nil)
	case FormatCodexHooks:
		changed, files, needsTrust, err = c.installCodex()
	case FormatCursor:
		changed, files, err = c.installCursor()
	case FormatCopilot:
		changed, files, err = c.installCopilot()
	case FormatZcode:
		changed, files, err = c.installZcode()
	case FormatAgy:
		changed, files, err = c.installAgy()
	case FormatKiro:
		changed, files, err = c.installKiro()
	case FormatHermes:
		changed, files, err = c.installHermes()
	case FormatOpenclaw:
		changed, files, err = c.installOpenclaw()
	case FormatExtension:
		changed, files, err = c.installExtension()
	case FormatDsh:
		changed, files, err = c.installDsh()
	default:
		return false, nil, false, fmt.Errorf("工具 %q 的格式族 %q 没有安装器", c.spec.ID, c.spec.Format)
	}
	return changed, files, needsTrust, err
}

func (c installCtx) remove() (removed bool, files []string, err error) {
	switch c.spec.Format {
	case FormatClaudeSettings:
		return c.removeTableDoc(c.claudeSettingsPath(), claudeGroupIsOurs)
	case FormatCodexHooks:
		return c.removeTableDoc(c.codexPath(), codexIsOurs)
	case FormatCursor:
		return c.removeTableDoc(c.cursorPath(), cursorIsOurs)
	case FormatCopilot:
		return c.removeTableDoc(c.copilotPath(), copilotIsOurs)
	case FormatZcode:
		return c.removeZcode()
	case FormatAgy:
		return c.removeAgy()
	case FormatKiro:
		return c.removeKiro()
	case FormatHermes:
		return c.removeHermes()
	case FormatOpenclaw:
		return c.removeOpenclaw()
	case FormatExtension:
		return c.removeExtension()
	case FormatDsh:
		return c.removeDsh()
	default:
		return false, nil, fmt.Errorf("工具 %q 的格式族 %q 没有安装器", c.spec.ID, c.spec.Format)
	}
}

func (c installCtx) hasOwn() (bool, error) {
	switch c.spec.Format {
	case FormatClaudeSettings:
		return c.hasTableDoc(c.claudeSettingsPath(), claudeGroupIsOurs)
	case FormatCodexHooks:
		return c.hasTableDoc(c.codexPath(), codexIsOurs)
	case FormatCursor:
		return c.hasTableDoc(c.cursorPath(), cursorIsOurs)
	case FormatCopilot:
		return c.hasTableDoc(c.copilotPath(), copilotIsOurs)
	case FormatZcode:
		return c.hasZcode()
	case FormatAgy:
		return c.hasAgy()
	case FormatKiro:
		return kiroOwned(c.kiroPath()), nil
	case FormatHermes:
		return c.hasHermes()
	case FormatOpenclaw:
		hookMd, _, _, err := c.openclawPaths()
		if err != nil {
			return false, err
		}
		return openclawOwned(hookMd), nil
	case FormatExtension:
		return extensionOwned(c.extensionPath()), nil
	case FormatDsh:
		return dshPatchMounted(c.dshPatchPath()), nil
	default:
		return false, fmt.Errorf("工具 %q 的格式族 %q 没有安装器", c.spec.ID, c.spec.Format)
	}
}

// ─── 合并类共用：{hooks:{<Event>:[...]}} 文档 ──────────────────────────────
//
// claude-settings / codex-hooks / cursor / copilot 四族的文档都是「hooks 表 →
// 事件 → 条目数组」。安装：逐事件读旧数组 → 滤掉 lumen 旧条目 → 追加期望条目
// → configedit.SetJSONMember 两级键 splice（他人条目与文件其余部分保原字节）。
// 卸载反向；JSONC 容忍只进读侧（剥注释会丢注释——qoder 等 settings 允许注释，
// 重写后是纯 JSON，与 teamai 同款例外）。

func emptyDoc() map[string]any { return map[string]any{} }

// eventKeys 返回该族的 {安装事件, 文件事件键} 对。多数族文件键 = PascalCase
// 安装事件；cursor 的文件键是 camelCase（宿主自己的事件名，见 cursorEvents）。
func (c installCtx) eventKeys() [][2]string {
	pairs := make([][2]string, 0, len(installEvents))
	if c.spec.Format == FormatCursor {
		for _, e := range installEvents {
			pairs = append(pairs, [2]string{e, cursorEvents[e]})
		}
		return pairs
	}
	for _, e := range installEvents {
		pairs = append(pairs, [2]string{e, e})
	}
	return pairs
}

// firstLine 返回文本的首行。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// claudeEntry 是 claude 形的一个 hook 组。
func claudeEntry(command string) map[string]any {
	return map[string]any{
		"matcher": "*",
		"hooks":   []any{map[string]any{"type": "command", "command": command}},
	}
}

// claudeGroupIsOurs 判断 hooks.<Event>[] 的一个组是否 lumen 的（组内任一命令带标记）。
func claudeGroupIsOurs(group map[string]any) bool {
	return commandListHasMarker(group["hooks"], nil)
}

// commandListHasMarker 检查 hooks 数组里每个条目的 command（extra 里可加别的
// 字段名，如 codex 的 commandWindows）。
func commandListHasMarker(v any, extra []string) bool {
	arr, ok := v.([]any)
	if !ok {
		return false
	}
	for _, h := range arr {
		m, ok := h.(map[string]any)
		if !ok {
			continue
		}
		if s, ok := m["command"].(string); ok && isLumenCommand(s) {
			return true
		}
		for _, k := range extra {
			if s, ok := m[k].(string); ok && isLumenCommand(s) {
				return true
			}
		}
	}
	return false
}

// docHooksTable 取文档的 hooks 表（缺失返回空 map）。
func docHooksTable(doc map[string]any) (map[string]any, bool) {
	t, ok := doc["hooks"].(map[string]any)
	if !ok {
		return map[string]any{}, false
	}
	return t, true
}

// eventArray 取表里某事件的数组；存在但非数组视为文件被外部改坏，报错拒绝。
func eventArray(table map[string]any, event string) ([]any, bool, error) {
	v, ok := table[event]
	if !ok || v == nil {
		return nil, false, nil
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, true, fmt.Errorf("hooks.%s 不是数组（%T），拒绝编辑；请手工检查该文件", event, v)
	}
	return arr, true, nil
}

// installTableDoc 见上方族注释。fresh：文件缺失时的新文档（各族的 version 等
// 基础成员在这里给）。post：写入前的额外步骤（muse 的 schema_version、cursor
// 的 version 兜底），返回改写后的 raw。
func (c installCtx) installTableDoc(path string, build func(event string) any, isOurs func(map[string]any) bool,
	fresh func() map[string]any, post func(raw []byte, doc map[string]any) ([]byte, error)) (bool, []string, error) {
	raw, doc, err := readJSONDoc(path, fresh)
	if err != nil {
		return false, nil, err
	}
	table, _ := docHooksTable(doc)
	changed := false
	for _, pair := range c.eventKeys() {
		event, fileKey := pair[0], pair[1]
		existing, present, err := eventArray(table, fileKey)
		if err != nil {
			return false, nil, err
		}
		kept := make([]any, 0, len(existing)+1)
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if ok && isOurs(gm) {
				continue // 旧 lumen 条目（可能是旧路径）由 desired 取代
			}
			kept = append(kept, g)
		}
		desired := append(kept, build(event))
		if present && jsonEqual(existing, desired) {
			continue // 条目已在且与期望一致：这个事件无操作
		}
		val, err := json.MarshalIndent(desired, "", "  ")
		if err != nil {
			return false, nil, err
		}
		raw, err = configedit.SetJSONMember(raw, "hooks", fileKey, val)
		if err != nil {
			return false, nil, err
		}
		changed = true
	}
	if post != nil {
		raw, err = post(raw, doc)
		if err != nil {
			return false, nil, err
		}
	}
	if err := configedit.WriteAtomic(path, normalizeJSONFile(raw), 0o644); err != nil {
		return false, nil, err
	}
	return changed, []string{path}, nil
}

// removeTableDoc 是四族共用的卸载：逐事件滤掉 lumen 条目；空数组删事件键。
// hooks 表本身保留（可能装着他人条目；空表无害）。
func (c installCtx) removeTableDoc(path string, isOurs func(map[string]any) bool) (bool, []string, error) {
	raw, doc, err := readJSONDoc(path, nil)
	if err != nil {
		return false, nil, err
	}
	if doc == nil {
		return false, nil, nil // 文件不存在：本来就没装
	}
	table, _ := docHooksTable(doc)
	removed := false
	for _, pair := range c.eventKeys() {
		fileKey := pair[1]
		existing, present, err := eventArray(table, fileKey)
		if err != nil {
			return false, nil, err
		}
		if !present {
			continue
		}
		kept := make([]any, 0, len(existing))
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if ok && isOurs(gm) {
				removed = true
				continue
			}
			kept = append(kept, g)
		}
		if len(kept) == len(existing) {
			continue
		}
		if len(kept) == 0 {
			raw, _, err = configedit.DelJSONMember(raw, "hooks", fileKey)
			if err != nil {
				return false, nil, err
			}
			continue
		}
		val, err := json.MarshalIndent(kept, "", "  ")
		if err != nil {
			return false, nil, err
		}
		raw, err = configedit.SetJSONMember(raw, "hooks", fileKey, val)
		if err != nil {
			return false, nil, err
		}
	}
	if removed {
		if err := configedit.WriteAtomic(path, normalizeJSONFile(raw), 0o644); err != nil {
			return false, nil, err
		}
	}
	return removed, []string{path}, nil
}

// hasTableDoc 报告文档里任一安装事件含有 lumen 条目。
func (c installCtx) hasTableDoc(path string, isOurs func(map[string]any) bool) (bool, error) {
	_, doc, err := readJSONDoc(path, nil)
	if err != nil || doc == nil {
		return false, err
	}
	table, _ := docHooksTable(doc)
	for _, pair := range c.eventKeys() {
		existing, present, err := eventArray(table, pair[1])
		if err != nil {
			return false, err
		}
		if !present {
			continue
		}
		for _, g := range existing {
			if gm, ok := g.(map[string]any); ok && isOurs(gm) {
				return true, nil
			}
		}
	}
	return false, nil
}

// ─── 各文件路径 ────────────────────────────────────────────────────────────

// claudeSettingsPath 是 claude-settings 族的配置文件。
func (c installCtx) claudeSettingsPath() string {
	return filepath.Join(c.home, "settings.json")
}

func (c installCtx) codexPath() string {
	if c.spec.ID == "muse" {
		// Muse Code 的 hook 条目在 settings.json（teamai definitions：channel
		// settings / format codex），且拒绝没有 schema_version: 1 的 settings。
		return filepath.Join(c.home, "settings.json")
	}
	return filepath.Join(c.home, "hooks.json")
}

func (c installCtx) cursorPath() string {
	return filepath.Join(c.home, "hooks.json")
}

func (c installCtx) copilotPath() string {
	return filepath.Join(c.home, "hooks", "lumen.json")
}

// ─── codex-hooks 族（codex / codex-internal / tcodex / muse）───────────────
//
// {hooks:{<Event>:[{hooks:[{type:"command",command,commandWindows,timeout}]}]}}。
// command 恒 POSIX 形、commandWindows 恒 cmd 形（teamai 同款不变式：两字段并存，
// 项目文件跨平台稳定）。muse 另需顶层 schema_version: 1。

func codexIsOurs(group map[string]any) bool {
	return commandListHasMarker(group["hooks"], []string{"commandWindows"})
}

// ensureMemberOf 是给 post 用的：确保 doc 里有某顶层成员（缺则整体重写补上）。
func ensureMemberOf(key string, value any) func([]byte, map[string]any) ([]byte, error) {
	return func(raw []byte, doc map[string]any) ([]byte, error) {
		if _, ok := doc[key]; ok {
			return raw, nil
		}
		out, _, err := ensureTopMembers(raw, map[string]any{key: value})
		return out, err
	}
}

func (c installCtx) installCodex() (bool, []string, bool, error) {
	build := func(event string) any {
		return map[string]any{"hooks": []any{map[string]any{
			"type":           "command",
			"command":        posixCommand(c.opts.LumenPath, event, c.spec.ID),
			"commandWindows": cmdCommand(c.opts.LumenPath, event, c.spec.ID),
			"timeout":        10,
		}}}
	}
	var post func([]byte, map[string]any) ([]byte, error)
	if c.spec.ID == "muse" {
		post = ensureMemberOf("schema_version", 1)
	}
	changed, files, err := c.installTableDoc(c.codexPath(), build, codexIsOurs, emptyDoc, post)
	return changed, files, c.spec.ID == "codex", err
}

// ─── cursor 族 ────────────────────────────────────────────────────────────
//
// <home>/hooks.json：{version:1,hooks:{sessionStart:[{command,timeout}],...}}，
// 事件名 camelCase（sessionStart/beforeSubmitPrompt/postToolUse/stop）。Windows
// 下 Cursor 用 PowerShell 跑 command（teamai toCursorEntry 的重写同款），POSIX
// 用 bash -lc 形。

var cursorEvents = map[string]string{
	"SessionStart":     "sessionStart",
	"UserPromptSubmit": "beforeSubmitPrompt",
	"PostToolUse":      "postToolUse",
	"Stop":             "stop",
}

func cursorIsOurs(entry map[string]any) bool {
	s, ok := entry["command"].(string)
	return ok && isLumenCommand(s)
}

func (c installCtx) installCursor() (bool, []string, error) {
	build := func(event string) any {
		cmd := posixCommand(c.opts.LumenPath, event, c.spec.ID)
		if c.win {
			cmd = powershellCommand(c.opts.LumenPath, event, c.spec.ID)
		}
		return map[string]any{"command": cmd, "timeout": 10}
	}
	fresh := func() map[string]any { return map[string]any{"version": 1} }
	changed, files, err := c.installTableDoc(c.cursorPath(), build, cursorIsOurs, fresh, ensureMemberOf("version", 1))
	return changed, files, err
}

// ─── copilot 族 ───────────────────────────────────────────────────────────
//
// <home>/hooks/lumen.json：{version:1,hooks:{SessionStart:[{type,bash,powershell,
// command,timeoutSec}]}}。bash 字段恒 POSIX 形、powershell 字段恒 PowerShell 形
// （宿主按平台挑字段，teamai toCopilotEntry 同款），command 字段跟随 bash。

func copilotIsOurs(entry map[string]any) bool {
	for _, k := range []string{"bash", "powershell", "command"} {
		if s, ok := entry[k].(string); ok && isLumenCommand(s) {
			return true
		}
	}
	return false
}

func (c installCtx) installCopilot() (bool, []string, error) {
	build := func(event string) any {
		posix := posixCommand(c.opts.LumenPath, event, c.spec.ID)
		return map[string]any{
			"type":       "command",
			"bash":       posix,
			"powershell": powershellCommand(c.opts.LumenPath, event, c.spec.ID),
			"command":    posix,
			"timeoutSec": 10,
		}
	}
	fresh := func() map[string]any { return map[string]any{"version": 1} }
	if err := os.MkdirAll(filepath.Dir(c.copilotPath()), 0o755); err != nil {
		return false, nil, err
	}
	changed, files, err := c.installTableDoc(c.copilotPath(), build, copilotIsOurs, fresh, ensureMemberOf("version", 1))
	return changed, files, err
}

// ─── zcode 族 ─────────────────────────────────────────────────────────────
//
// <home>/config.json 的 hooks.events.<Event>（PascalCase 事件；ZCode 恰支持七
// 种，lumen 用其中四种），组形同 claude 但条目是 type:"process" 的 argv——
// command 是可执行文件、args 是参数向量（无 shell，跨平台最稳；ZCode 官方
// schema：process 钩子的 command 是字符串、args 是数组）。同时确保
// hooks.enabled:true——配置文件 hook 默认关闭，不打开永不触发。ZCode 对 hooks
// 块是严格 schema（只认 enabled/events/timeoutMs/maxOutputBytes），lumen 只写
// 这两个键，其余键与文件其余部分原样保留。

func (c installCtx) zcodePath() string {
	return filepath.Join(c.home, "config.json")
}

func zcodeGroupIsOurs(group map[string]any) bool {
	hooks, ok := group["hooks"].([]any)
	if !ok {
		return false
	}
	for _, h := range hooks {
		m, ok := h.(map[string]any)
		if !ok {
			continue
		}
		cmd, _ := m["command"].(string)
		var tail strings.Builder
		if arr, ok := m["args"].([]any); ok {
			for _, a := range arr {
				tail.WriteString(" ")
				tail.WriteString(fmt.Sprint(a))
			}
		}
		if isLumenCommand(cmd + tail.String()) {
			return true
		}
	}
	return false
}

func (c installCtx) installZcode() (bool, []string, error) {
	path := c.zcodePath()
	raw, doc, err := readJSONDoc(path, emptyDoc)
	if err != nil {
		return false, nil, err
	}
	table, _ := docHooksTable(doc)
	events, _ := table["events"].(map[string]any)
	if events == nil {
		events = map[string]any{}
	}
	changed := false
	for _, event := range installEvents {
		existing, present, err := eventArray(events, event)
		if err != nil {
			return false, nil, err
		}
		kept := make([]any, 0, len(existing)+1)
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if ok && zcodeGroupIsOurs(gm) {
				continue
			}
			kept = append(kept, g)
		}
		desired := append(kept, map[string]any{
			"hooks": []any{map[string]any{
				"type":      "process",
				"command":   c.opts.LumenPath,
				"args":      []any{"hook", event, "--tool", c.spec.ID},
				"timeoutMs": 60000,
			}},
		})
		if present && jsonEqual(existing, desired) {
			continue
		}
		events[event] = desired
		changed = true
	}
	val, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		return false, nil, err
	}
	raw, err = configedit.SetJSONMember(raw, "hooks", "events", val)
	if err != nil {
		return false, nil, err
	}
	if enabled, _ := table["enabled"].(bool); !enabled {
		if raw, err = configedit.SetJSONMember(raw, "hooks", "enabled", []byte("true")); err != nil {
			return false, nil, err
		}
		changed = true
	}
	if err := configedit.WriteAtomic(path, normalizeJSONFile(raw), 0o644); err != nil {
		return false, nil, err
	}
	return changed, []string{path}, nil
}

func (c installCtx) removeZcode() (bool, []string, error) {
	path := c.zcodePath()
	raw, doc, err := readJSONDoc(path, nil)
	if err != nil || doc == nil {
		return false, nil, err
	}
	table, _ := docHooksTable(doc)
	events, _ := table["events"].(map[string]any)
	if events == nil {
		return false, nil, nil
	}
	removed := false
	for _, event := range installEvents {
		existing, present, err := eventArray(events, event)
		if err != nil {
			return false, nil, err
		}
		if !present {
			continue
		}
		kept := make([]any, 0, len(existing))
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if ok && zcodeGroupIsOurs(gm) {
				removed = true
				continue
			}
			kept = append(kept, g)
		}
		if len(kept) == len(existing) {
			continue
		}
		if len(kept) == 0 {
			delete(events, event)
			continue
		}
		events[event] = kept
	}
	if !removed {
		return false, nil, nil
	}
	// 事件表空了就整个删掉 events 键。hooks.enabled 是用户级开关（teamai 同款
	// 裁决）：卸载不回拨——用户可能装了自己的 hook 并依赖它开着。
	if len(events) == 0 {
		raw, _, err = configedit.DelJSONMember(raw, "hooks", "events")
	} else {
		var val []byte
		val, err = json.MarshalIndent(events, "", "  ")
		if err != nil {
			return false, nil, err
		}
		raw, err = configedit.SetJSONMember(raw, "hooks", "events", val)
	}
	if err != nil {
		return false, nil, err
	}
	if err := configedit.WriteAtomic(path, normalizeJSONFile(raw), 0o644); err != nil {
		return false, nil, err
	}
	return true, []string{path}, nil
}

func (c installCtx) hasZcode() (bool, error) {
	_, doc, err := readJSONDoc(c.zcodePath(), nil)
	if err != nil || doc == nil {
		return false, err
	}
	table, _ := docHooksTable(doc)
	events, _ := table["events"].(map[string]any)
	for _, event := range installEvents {
		existing, present, err := eventArray(events, event)
		if err != nil {
			return false, err
		}
		if !present {
			continue
		}
		for _, g := range existing {
			if gm, ok := g.(map[string]any); ok && zcodeGroupIsOurs(gm) {
				return true, nil
			}
		}
	}
	return false, nil
}

// ─── agy（Antigravity）：单条目对象形 ─────────────────────────────────────
//
// <home>/config/hooks.json 是「命名 hook 的对象」，lumen 只拥有名字 "lumen"，
// 他人名字整键保留。事件键沿用宿主的 PascalCase（SessionStart/PreInvocation/
// PostToolUse/Stop；PreInvocation 归一为 prompt_submit）。POSIX 下宿主用 sh -c
// 跑命令、Windows 用 cmd /c（teamai dispatchCommand 同款分叉）。

const agyHookName = "lumen"

func (c installCtx) agyPath() string {
	return filepath.Join(c.home, "config", "hooks.json")
}

func (c installCtx) installAgy() (bool, []string, error) {
	path := c.agyPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, nil, err
	}
	_, doc, err := readJSONDoc(path, emptyDoc)
	if err != nil {
		return false, nil, err
	}
	// 文件事件键用 agy 的原生名（teamai 同款）：它的 prompt 事件叫 PreInvocation。
	agyKeys := map[string]string{
		"SessionStart":     "SessionStart",
		"UserPromptSubmit": "PreInvocation",
		"PostToolUse":      "PostToolUse",
		"Stop":             "Stop",
	}
	desired := map[string]any{}
	for _, event := range installEvents {
		cmd := map[string]any{"type": "command", "command": c.agyCommand(event), "timeout": 60}
		if event == "PostToolUse" {
			desired[agyKeys[event]] = []any{map[string]any{"matcher": "*", "hooks": []any{cmd}}}
			continue
		}
		desired[agyKeys[event]] = []any{cmd}
	}
	if existing, ok := doc[agyHookName]; ok && jsonEqual(existing, desired) {
		return false, []string{path}, nil
	}
	doc[agyHookName] = desired
	if err := writeJSONFile(path, doc); err != nil {
		return false, nil, err
	}

	return true, []string{path}, nil
}

func (c installCtx) removeAgy() (bool, []string, error) {
	path := c.agyPath()
	_, doc, err := readJSONDoc(path, nil)
	if err != nil || doc == nil {
		return false, nil, err
	}
	if _, ok := doc[agyHookName]; !ok {
		return false, nil, nil
	}
	delete(doc, agyHookName)
	if len(doc) == 0 {
		// 文件里只剩过 lumen 一个名字：整个文件撤掉（多半也是 lumen 建的）。
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, nil, err
		}
		return true, nil, nil
	}
	if err := writeJSONFile(path, doc); err != nil {
		return false, nil, err
	}
	return true, []string{path}, nil
}

func (c installCtx) hasAgy() (bool, error) {
	_, doc, err := readJSONDoc(c.agyPath(), nil)
	if err != nil || doc == nil {
		return false, err
	}
	_, ok := doc[agyHookName]
	return ok, nil
}

func (c installCtx) agyCommand(event string) string {
	if c.win {
		return plainCommand(c.opts.LumenPath, event, c.spec.ID)
	}
	return fmt.Sprintf(`"%s" hook %s --tool %s 2>/dev/null || true`, c.opts.LumenPath, event, c.spec.ID)
}

// ─── 生成文件族：kiro ─────────────────────────────────────────────────────
//
// Kiro 扫描 <home>/hooks 下全部 hook 文件，lumen 写独立文件 lumen.json，不动
// Kiro 自己的配置。文件是 lumen 专属：已存在且 hooks[].name 不带 lumen- 前缀 →
// 拒绝（他人的同名文件）。v1 只装 session-start 一个 hook（teamai 的 Kiro 适配
// 也只有这一个；接收器的 kindMap 对 kiro 也只认 sessionBegin）。

func (c installCtx) kiroPath() string {
	return filepath.Join(c.home, "hooks", "lumen.json")
}

// kiroOwned 报告该文件是 lumen 的（hooks[].name 全部带 lumen- 前缀才算）。
func kiroOwned(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var doc struct {
		Hooks []struct {
			Name string `json:"name"`
		} `json:"hooks"`
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.Hooks) == 0 {
		return false
	}
	for _, h := range doc.Hooks {
		if !strings.HasPrefix(h.Name, "lumen-") {
			return false
		}
	}
	return true
}

func (c installCtx) installKiro() (bool, []string, error) {
	path := c.kiroPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, nil, err
	}
	if existing, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(existing)) > 0 && !kiroOwned(path) {
		return false, nil, fmt.Errorf("%s 已存在且不是 lumen 的文件；请移开或改名后再装", path)
	}
	desired, err := json.MarshalIndent(map[string]any{
		"version": "v1",
		"hooks": []any{map[string]any{
			"name":    "lumen-session-start",
			"trigger": "SessionStart",
			"enabled": true,
			"action": map[string]any{
				"type":    "command",
				"command": posixCommand(c.opts.LumenPath, "SessionStart", c.spec.ID),
			},
			"timeout": 30,
		}},
	}, "", "  ")
	if err != nil {
		return false, nil, err
	}
	desired = append(desired, '\n')
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, desired) {
		return false, []string{path}, nil
	}
	if err := configedit.WriteAtomic(path, desired, 0o644); err != nil {
		return false, nil, err
	}
	return true, []string{path}, nil
}

func (c installCtx) removeKiro() (bool, []string, error) {
	path := c.kiroPath()
	if !kiroOwned(path) {
		return false, nil, nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, nil, err
	}
	return true, []string{path}, nil
}

// ─── 生成文件族：hermes ───────────────────────────────────────────────────
//
// 三件套：<home>/hooks/lumen-status-report.sh 脚本 + <home>/config.yaml 的
// hooks.on_session_start 追加条目 + <home>/shell-hooks-allowlist.json 追加
// approval。yaml 用文本行级操作（保注释、保他人条目）；命令字符串是带引号的
// 脚本路径（Hermes 对命令先分词，一个带引号路径 = 一个参数，teamai 同款）。

func (c installCtx) hermesScriptPath() string {
	return filepath.Join(c.home, "hooks", "lumen-status-report.sh")
}

func (c installCtx) hermesConfigPath() string {
	return filepath.Join(c.home, "config.yaml")
}

func (c installCtx) hermesAllowlistPath() string {
	return filepath.Join(c.home, "shell-hooks-allowlist.json")
}

// hermesScriptCommand 是脚本在 config.yaml / allowlist 里的命令字符串（带引号）。
func (c installCtx) hermesScriptCommand() string {
	if c.win {
		return `"` + c.hermesScriptPath() + `"`
	}
	return `'` + c.hermesScriptPath() + `'`
}

const (
	hermesMarker  = "[lumen]"
	hermesEvent   = "on_session_start" // hermes 的 shell hook 事件名
	hermesTimeout = "60"
)

func (c installCtx) installHermes() (bool, []string, error) {
	script := c.hermesScriptPath()
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		return false, nil, err
	}
	changed := false
	files := []string{script}
	content := strings.Join([]string{
		"#!/usr/bin/env bash",
		"# " + hermesMarker + " status-report hook — generated by lumen, do not edit.",
		fmt.Sprintf(`'%s' hook session-start --tool %s >/dev/null 2>&1 || true`, c.opts.LumenPath, c.spec.ID),
		"",
	}, "\n")
	old, err := os.ReadFile(script)
	switch {
	case err == nil:
		if len(bytes.TrimSpace(old)) > 0 && !strings.Contains(string(old), hermesMarker) {
			return false, nil, fmt.Errorf("%s 已存在且不是 lumen 的脚本；请移开后再装", script)
		}
		if string(old) != content {
			changed = true
		}
	case errors.Is(err, fs.ErrNotExist):
		changed = true
	default:
		return false, nil, err
	}
	if changed {
		if err := configedit.WriteAtomic(script, []byte(content), 0o755); err != nil {
			return false, nil, err
		}
	}
	if !c.win {
		// 脚本要可执行；Windows 形态（含测试的 GOOS 注入）跳过。
		if err := os.Chmod(script, 0o755); err != nil {
			return false, nil, err
		}
	}
	yamlChanged, err := hermesYamlUpsert(c.hermesConfigPath(), c.hermesScriptCommand())
	if err != nil {
		return false, nil, err
	}
	changed = changed || yamlChanged
	files = append(files, c.hermesConfigPath())
	alChanged, err := c.hermesAllowlistUpsert()
	if err != nil {
		return false, nil, err
	}
	changed = changed || alChanged
	files = append(files, c.hermesAllowlistPath())
	return changed, files, nil
}

func (c installCtx) removeHermes() (bool, []string, error) {
	removed := false
	files := []string{c.hermesScriptPath(), c.hermesConfigPath(), c.hermesAllowlistPath()}
	script := c.hermesScriptPath()
	if data, err := os.ReadFile(script); err == nil && strings.Contains(string(data), hermesMarker) {
		if err := os.Remove(script); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, files, err
		}
		removed = true
	}
	yamlRemoved, err := hermesYamlRemove(c.hermesConfigPath(), c.hermesScriptCommand())
	if err != nil {
		return removed, files, err
	}
	removed = removed || yamlRemoved
	alRemoved, err := c.hermesAllowlistRemove()
	if err != nil {
		return removed, files, err
	}
	return removed || alRemoved, files, nil
}

func (c installCtx) hasHermes() (bool, error) {
	data, err := os.ReadFile(c.hermesScriptPath())
	if err != nil {
		return false, nil
	}
	return strings.Contains(string(data), hermesMarker), nil
}

// hermesAllowlistUpsert 往 shell-hooks-allowlist.json 的 approvals 追加
// {event, command}（缺文件则建；已批准则无操作）。
func (c installCtx) hermesAllowlistUpsert() (bool, error) {
	path := c.hermesAllowlistPath()
	doc := map[string]any{}
	if raw, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(raw, &doc) != nil {
			return false, fmt.Errorf("%s 不是合法 JSON，拒绝编辑", path)
		}
	}
	approvals, _ := doc["approvals"].([]any)
	for _, a := range approvals {
		if m, ok := a.(map[string]any); ok && m["event"] == hermesEvent && m["command"] == c.hermesScriptCommand() {
			return false, nil
		}
	}
	doc["approvals"] = append(approvals, map[string]any{"event": hermesEvent, "command": c.hermesScriptCommand()})
	return true, writeJSONFile(path, doc)
}

// hermesAllowlistRemove 撤掉自己的 approval；文件因此变空则整个删除（他人
// approval 还在时文件保留）。
func (c installCtx) hermesAllowlistRemove() (bool, error) {
	path := c.hermesAllowlistPath()
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return false, nil // 不是 JSON：不是 lumen 建的，不动
	}
	approvals, _ := doc["approvals"].([]any)
	kept := make([]any, 0, len(approvals))
	found := false
	for _, a := range approvals {
		if m, ok := a.(map[string]any); ok && m["event"] == hermesEvent && m["command"] == c.hermesScriptCommand() {
			found = true
			continue
		}
		kept = append(kept, a)
	}
	if !found {
		return false, nil
	}
	if len(kept) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	doc["approvals"] = kept
	return true, writeJSONFile(path, doc)
}

var (
	hermesHooksRe  = regexp.MustCompile(`^hooks:\s*(?:#.*)?$`)
	hermesEventRe  = regexp.MustCompile(`^(\s+)` + hermesEvent + `:\s*(.*?)\s*$`)
	hermesItemRe   = regexp.MustCompile(`^(\s*)-\s+(.*)$`)
	hermesTopKeyRe = regexp.MustCompile(`^\S`)
)

// hermesYamlUpsert 在 config.yaml 的 hooks.<event> 列表里追加（或确认已有）
// 一条 `- command: <command>`。文本行级操作：只匹配自己的命令串，他人条目与
// 注释原样保留。对非列表形态（内联 map 等）报错让人工处理，绝不覆盖。
func hermesYamlUpsert(path, command string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	lines := splitYAMLLines(data)
	hooksIdx := -1
	for i, l := range lines {
		if hermesHooksRe.MatchString(l) {
			hooksIdx = i
			break
		}
	}
	if hooksIdx < 0 {
		// 没有 hooks: 块：文件尾追加一块（前面留一个空行）。
		block := []string{
			"hooks:",
			"  " + hermesEvent + ":",
			"    - command: " + command,
			"      timeout: " + hermesTimeout,
		}
		if len(lines) > 0 && lines[len(lines)-1] != "" {
			lines = append(lines, "")
		}
		lines = append(lines, block...)
		return true, writeYAMLLines(path, lines)
	}
	// hooks: 块内找 on_session_start:（到下一个顶层键为止）。
	blockEnd := len(lines)
	evIdx, evIndent, inline := -1, "  ", ""
	for i := hooksIdx + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.TrimSpace(l) != "" && hermesTopKeyRe.MatchString(l) {
			blockEnd = i
			break
		}
		if m := hermesEventRe.FindStringSubmatch(l); m != nil {
			evIdx, evIndent, inline = i, m[1], m[2]
		}
	}
	if evIdx < 0 {
		// hooks: 块里没有该事件：插在块尾（下一个顶层键之前）。
		item := []string{
			evIndent + hermesEvent + ":",
			evIndent + "  - command: " + command,
			evIndent + "    timeout: " + hermesTimeout,
		}
		return true, writeYAMLLines(path, insertLines(lines, blockEnd, item))
	}
	if inline != "" {
		if inline == "[]" {
			// 空列表展开成列表形态。
			repl := []string{
				evIndent + hermesEvent + ":",
				evIndent + "  - command: " + command,
				evIndent + "    timeout: " + hermesTimeout,
			}
			return true, writeYAMLLines(path, append(append(lines[:evIdx:evIdx], repl...), lines[evIdx+1:]...))
		}
		return false, fmt.Errorf("%s 的 hooks.%s 不是列表（内联 %q），拒绝编辑；请手工整理后重试", path, hermesEvent, inline)
	}
	// 逐条扫描事件列表：已有自己的命令 → 无操作。扫描在下一个同级键处停止
	//（缩进不深于事件键的行是兄弟键，不是本事件的条目）。
	dashIndent := len(evIndent) + 2
	lastItem, lastIndent := -1, dashIndent
	for i := evIdx + 1; i < blockEnd; i++ {
		l := lines[i]
		if strings.TrimSpace(l) == "" {
			continue
		}
		if indentOf(l) <= len(evIndent) {
			break // 下一个事件键：本事件的列表到此为止
		}
		m := hermesItemRe.FindStringSubmatch(l)
		if m == nil || len(m[1]) > dashIndent+1 {
			continue
		}
		lastItem, lastIndent = i, len(m[1])
		if m[2] == "command: "+command {
			return false, nil
		}
	}
	// 插入点：最后一个条目及其续行之后；没有条目则紧跟事件键。
	pos := evIdx + 1
	if lastItem >= 0 {
		pos = lastItem + 1
		for pos < blockEnd {
			l := lines[pos]
			if strings.TrimSpace(l) == "" || hermesItemRe.MatchString(l) ||
				!strings.HasPrefix(l, strings.Repeat(" ", lastIndent+1)) {
				break
			}
			pos++
		}
	}
	item := []string{
		strings.Repeat(" ", lastIndent) + "- command: " + command,
		strings.Repeat(" ", lastIndent+2) + "timeout: " + hermesTimeout,
	}
	return true, writeYAMLLines(path, insertLines(lines, pos, item))
}

// hermesYamlRemove 从 config.yaml 撤掉自己的那条命令；事件列表因此变空则删
// 事件键，hooks: 块因此变空则连 hooks: 键一起删。他人条目与注释原样保留。
func hermesYamlRemove(path, command string) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lines := splitYAMLLines(data)
	hooksIdx := -1
	for i, l := range lines {
		if hermesHooksRe.MatchString(l) {
			hooksIdx = i
			break
		}
	}
	if hooksIdx < 0 {
		return false, nil
	}
	blockEnd := len(lines)
	evIdx, evIndent := -1, ""
	for i := hooksIdx + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.TrimSpace(l) != "" && hermesTopKeyRe.MatchString(l) {
			blockEnd = i
			break
		}
		if m := hermesEventRe.FindStringSubmatch(l); m != nil {
			evIdx, evIndent = i, m[1]
		}
	}
	if evIdx < 0 {
		return false, nil
	}
	dashIndent := len(evIndent) + 2
	ourItem, ourIndent := -1, dashIndent
	for i := evIdx + 1; i < blockEnd; i++ {
		l := lines[i]
		if strings.TrimSpace(l) == "" {
			continue
		}
		if indentOf(l) <= len(evIndent) {
			break // 同级或更浅的键（下一个事件键）：本事件的列表到此为止
		}
		m := hermesItemRe.FindStringSubmatch(l)
		if m == nil || len(m[1]) > dashIndent+1 {
			continue
		}
		if m[2] == "command: "+command {
			ourItem, ourIndent = i, len(m[1])
			break
		}
	}
	if ourItem < 0 {
		return false, nil
	}
	// 删条目行 + 它的续行（比条目更深缩进的非列表行，如 timeout: 60）。
	end := ourItem + 1
	for end < blockEnd {
		l := lines[end]
		if strings.TrimSpace(l) == "" || hermesItemRe.MatchString(l) ||
			!strings.HasPrefix(l, strings.Repeat(" ", ourIndent+1)) {
			break
		}
		end++
	}
	lines = append(lines[:ourItem], lines[end:]...)
	// 事件列表空了（到下一顶层键之间没有条目行）→ 删事件键。
	if hermesListEmpty(lines, evIdx) {
		lines = append(lines[:evIdx], lines[evIdx+1:]...)
		// hooks: 块空了（到下一顶层键之间只剩空行与注释）→ 连 hooks: 键删掉。
		if hermesBlockEmpty(lines, hooksIdx) {
			lines = append(lines[:hooksIdx], lines[hooksIdx+1:]...)
		}
	}
	return true, writeYAMLLines(path, lines)
}

// hermesListEmpty 报告从第 from 行的列表键往下（到下一顶层键）是否没有条目行。
func hermesListEmpty(lines []string, from int) bool {
	for i := from + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if hermesTopKeyRe.MatchString(l) {
			return true
		}
		return !hermesItemRe.MatchString(l)
	}
	return true
}

// hermesBlockEmpty 报告从第 from 行的块键往下（到下一顶层键）是否只剩空行与注释。
func hermesBlockEmpty(lines []string, from int) bool {
	for i := from + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		return hermesTopKeyRe.MatchString(l)
	}
	return true
}

// indentOf 数行首空格数（YAML 不允许 tab 缩进；出现 tab 按 0 处理，落到
// 「同级键」判定上，宁可保守）。
func indentOf(l string) int {
	n := 0
	for n < len(l) && l[n] == ' ' {
		n++
	}
	return n
}

func splitYAMLLines(data []byte) []string {
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func writeYAMLLines(path string, lines []string) error {
	if len(lines) == 0 {
		return os.WriteFile(path, nil, 0o644)
	}
	return configedit.WriteAtomic(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func insertLines(lines []string, at int, ins []string) []string {
	out := make([]string, 0, len(lines)+len(ins))
	out = append(out, lines[:at]...)
	out = append(out, ins...)
	return append(out, lines[at:]...)
}

// ─── 生成文件族：openclaw ─────────────────────────────────────────────────
//
// hook 装在 openclaw 的默认工作区 <workspace>/hooks/lumen-status-report/ 下
// （HOOK.md + handler.ts）。workspace 按 openclaw 自己的解析顺序：openclaw.json
// 的 agents.defaults.workspace → <stateDir>/workspace。v1 不写 openclaw.json 的
// hooks.internal.entries 开关（teamai 的经验：写第一个具名条目会把开放发现变成
// 单项白名单，悄悄停掉用户其他 hook——留给 `openclaw hooks enable` ）。

func (c installCtx) openclawPaths() (hookMd, handlerTs string, ok bool, err error) {
	ws := ""
	if data, err := os.ReadFile(filepath.Join(c.home, "openclaw.json")); err == nil {
		var cfg struct {
			Agents struct {
				Defaults struct {
					Workspace string `json:"workspace"`
				} `json:"defaults"`
			} `json:"agents"`
		}
		if json.Unmarshal(data, &cfg) == nil {
			ws = strings.TrimSpace(cfg.Agents.Defaults.Workspace)
		}
	}
	if ws == "" {
		ws = filepath.Join(c.home, "workspace")
	}
	if !filepath.IsAbs(ws) {
		ws = filepath.Join(c.home, ws)
	}
	dir := filepath.Join(ws, "hooks", "lumen-status-report")
	return filepath.Join(dir, "HOOK.md"), filepath.Join(dir, "handler.ts"), true, nil
}

const openclawEventMap = `{"command:new":"session-start","command:reset":"session-start","session:auto-reset":"session-start","gateway:startup":"session-start","message:received":"prompt-submit"}`

// openclawOwned 报告 HOOK.md 是 lumen 的（带标记）。
func openclawOwned(hookMd string) bool {
	data, err := os.ReadFile(hookMd)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), hermesMarker)
}

func (c installCtx) installOpenclaw() (bool, []string, error) {
	hookMd, handlerTs, _, err := c.openclawPaths()
	if err != nil {
		return false, nil, err
	}
	if err := os.MkdirAll(filepath.Dir(hookMd), 0o755); err != nil {
		return false, nil, err
	}
	if openclawForeign(hookMd) {
		return false, nil, fmt.Errorf("%s 已存在且不是 lumen 的文件；请移开后再装", hookMd)
	}
	md := strings.Join([]string{
		"---",
		"name: lumen-status-report",
		// description 必须带引号：裸的 [lumen] 开头值是 YAML 流序列 + 标量，
		// 解析报错（teamai 同款坑）。
		`description: "[lumen] Forwards agent events to the lumen hook receiver."`,
		"metadata:",
		`  {"openclaw":{"events":["command:new","command:reset","session:auto-reset","gateway:startup","message:received"],"hookKey":"lumen-status-report"}}`,
		"handler: ./handler.ts",
		"---",
		"",
		"[lumen] Forwards agent events to `lumen hook --tool " + c.spec.ID + "`.",
		"Managed by lumen — do not edit by hand.",
		"",
	}, "\n")
	ts := buildOpenclawHandler(c.opts.LumenPath, c.spec.ID)
	changed := false
	for _, f := range []struct{ path, content string }{{hookMd, md}, {handlerTs, ts}} {
		if old, err := os.ReadFile(f.path); err == nil && string(old) == f.content {
			continue
		}
		if err := configedit.WriteAtomic(f.path, []byte(f.content), 0o644); err != nil {
			return false, nil, err
		}
		changed = true
	}
	return changed, []string{hookMd, handlerTs}, nil
}

// openclawForeign 报告 HOOK.md 在场但不是 lumen 的。
func openclawForeign(hookMd string) bool {
	old, err := os.ReadFile(hookMd)
	return err == nil && len(bytes.TrimSpace(old)) > 0 && !strings.Contains(string(old), hermesMarker)
}

func (c installCtx) removeOpenclaw() (bool, []string, error) {
	hookMd, handlerTs, _, err := c.openclawPaths()
	if err != nil {
		return false, nil, err
	}
	if !openclawOwned(hookMd) {
		return false, nil, nil // 没装，或 HOOK.md 被他人占了
	}
	removed := false
	for _, f := range []string{hookMd, handlerTs} {
		if err := os.Remove(f); err == nil {
			removed = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return removed, nil, err
		}
	}
	// 收掉空目录（hooks/lumen-status-report 与 hooks；非空时 Remove 失败，忽略）。
	os.Remove(filepath.Dir(hookMd))
	os.Remove(filepath.Dir(filepath.Dir(hookMd)))
	return removed, []string{hookMd, handlerTs}, nil
}

// buildOpenclawHandler 生成 handler.ts：把 OpenClaw 事件映射成 lumen 事件，
// fire-and-forget 地喂给 `lumen hook`。
func buildOpenclawHandler(lumenPath, tool string) string {
	return `// [lumen] status-report handler — generated by lumen, do not edit.
//
// Maps OpenClaw events onto ` + "`lumen hook <event> --tool " + tool + "`" + ` and feeds the
// same stdin payload shape the other adapters use (cwd / session_id). The child
// is fire-and-forget; every failure is swallowed so the agent is never blocked.

import { spawn } from 'node:child_process';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const EVENT_MAP: Record<string, string> = ` + openclawEventMap + `;
const LUMEN = ` + jsonString(lumenPath) + `;
const TOOL = ` + jsonString(tool) + `;
const HOOK_WORKSPACE = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');

type HookEvent = { type?: unknown; action?: unknown; sessionKey?: unknown; context?: { workspaceDir?: unknown } | null };

export default async function handler(event?: HookEvent): Promise<void> {
  if (!event || typeof event.type !== 'string' || typeof event.action !== 'string') return;
  const dispatch = EVENT_MAP[event.type + ':' + event.action];
  if (!dispatch) return;
  const ws = event.context?.workspaceDir;
  const payload: Record<string, string> = {
    cwd: typeof ws === 'string' && ws ? ws : HOOK_WORKSPACE,
  };
  if (typeof event.sessionKey === 'string' && event.sessionKey) payload.session_id = event.sessionKey;
  try {
    const child = spawn(LUMEN, ['hook', dispatch, '--tool', TOOL], {
      stdio: ['pipe', 'ignore', 'ignore'],
      windowsHide: true,
    });
    child.on('error', () => {});
    child.stdin?.on('error', () => {});
    child.stdin?.end(JSON.stringify(payload));
  } catch {
    // never block the agent
  }
}
`
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// ─── 扩展族（omp / pi / opencode）：生成 TS 扩展 ─────────────────────────
//
// 三家都没有 shell 命令 hook 列表，靠自动加载 TS 扩展/插件。lumen 写单个
// lumen-hooks.ts（订阅宿主事件 → spawn `lumen hook`），骨架照 teamai 的生成
// 文件但去掉 team hooks / instructions 桥。目录：omp、pi 是 <home>/extensions，
// opencode 是 <home>/plugin。

func (c installCtx) extensionPath() string {
	if c.spec.ID == "opencode" {
		return filepath.Join(c.home, "plugin", "lumen-hooks.ts")
	}
	// omp / pi：agent 目录下的 extensions/
	return filepath.Join(c.home, "extensions", "lumen-hooks.ts")
}

// extensionOwned 报告文件头带 lumen 标记（他人同名文件不动）。
func extensionOwned(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(firstLine(string(data)), hermesMarker)
}

func (c installCtx) installExtension() (bool, []string, error) {
	path := c.extensionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, nil, err
	}
	if existing, err := os.ReadFile(path); err == nil && len(bytes.TrimSpace(existing)) > 0 && !extensionOwned(path) {
		return false, nil, fmt.Errorf("%s 已存在且不是 lumen 的扩展；请移开后再装", path)
	}
	content := buildExtensionSource(c.spec.ID, c.opts.LumenPath)
	if old, err := os.ReadFile(path); err == nil && string(old) == content {
		return false, []string{path}, nil
	}
	if err := configedit.WriteAtomic(path, []byte(content), 0o644); err != nil {
		return false, nil, err
	}
	return true, []string{path}, nil
}

func (c installCtx) removeExtension() (bool, []string, error) {
	path := c.extensionPath()
	if !extensionOwned(path) {
		return false, nil, nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, nil, err
	}
	return true, []string{path}, nil
}

// buildExtensionSource 生成 omp / pi 的扩展源码（订阅四事件 → spawn lumen）。
// opencode 的插件形不同（默认导出对象 + 事件总线），见 buildOpencodePlugin。
func buildExtensionSource(host, lumenPath string) string {
	prelude := `// [lumen] hooks extension — generated by lumen, do not edit.
//
// Bridges ` + host + ` lifecycle events to the lumen hook receiver
// (` + "`lumen hook <event> --tool " + host + "`" + `): the child gets the same stdin JSON shape
// as shell hooks (cwd / session_id / prompt / tool_name). Everything is
// fire-and-forget; errors are swallowed so the agent is never blocked.

import { spawn } from "node:child_process";

const LUMEN = ` + jsonString(lumenPath) + `;
const TOOL = ` + jsonString(host) + `;

/** Pull the session id off a host context, defensively — shapes differ across host versions. */
const sessionOf = (ctx) => {
  try {
    const id = ctx && ctx.sessionManager && ctx.sessionManager.getSessionId && ctx.sessionManager.getSessionId();
    return typeof id === "string" && id ? { session_id: id } : {};
  } catch {
    return {};
  }
};

const dispatch = (event, ctx, extra) => {
  try {
    const fields = ctx && typeof ctx.cwd === "string" && ctx.cwd ? { cwd: ctx.cwd } : {};
    const child = spawn(LUMEN, ["hook", event, "--tool", TOOL], {
      stdio: ["pipe", "ignore", "ignore"],
      windowsHide: true,
    });
    child.on("error", () => {});
    child.stdin?.on("error", () => {});
    child.stdin?.end(JSON.stringify({ ...fields, ...sessionOf(ctx), ...(extra || {}) }));
  } catch {
    // never block the agent
  }
};
`
	var subs string
	switch host {
	case "omp":
		subs = `
export default function lumenHooks(omp) {
  omp.on("session_start", (_event, ctx) => dispatch("session-start", ctx));
  omp.on("before_agent_start", (event, ctx) =>
    dispatch("prompt-submit", ctx, { prompt: typeof event?.prompt === "string" ? event.prompt : "" }));
  omp.on("tool_result", (event, ctx) =>
    dispatch("post-tool-use", ctx, { tool_name: typeof event?.toolName === "string" ? event.toolName : "" }));
  omp.on("session_stop", (_event, ctx) => dispatch("stop", ctx));
}
`
	case "pi":
		subs = `
export default function lumenHooks(pi) {
  pi.on("session_start", (_event, ctx) => dispatch("session-start", ctx));
  pi.on("before_agent_start", (event, ctx) =>
    dispatch("prompt-submit", ctx, { prompt: typeof event?.prompt === "string" ? event.prompt : "" }));
  pi.on("tool_execution_end", (event, ctx) =>
    dispatch("post-tool-use", ctx, { tool_name: typeof event?.toolName === "string" ? event.toolName : "" }));
  pi.on("agent_settled", (_event, ctx) => dispatch("stop", ctx));
}
`
	case "opencode":
		// OpenCode 是插件形：默认导出对象（事件总线 + 生命周期钩子），不是
		// on() 订阅，所以整文件单独生成（teamai opencode-hooks 同款骨架）。
		return `// [lumen] hooks extension — generated by lumen, do not edit.
//
// Bridges OpenCode lifecycle events to the lumen hook receiver
// (` + "`lumen hook <event> --tool opencode`" + `): session.created → session-start,
// session.idle → stop, chat.message → prompt-submit, tool.execute.after →
// post-tool-use. Fire-and-forget; errors are swallowed so the agent is never
// blocked.

import { spawn } from "node:child_process";

const LUMEN = ` + jsonString(lumenPath) + `;
const TOOL = "opencode";
const CWD = process.cwd();

const dispatch = (event, session, extra) => {
  try {
    const child = spawn(LUMEN, ["hook", event, "--tool", TOOL], {
      stdio: ["pipe", "ignore", "ignore"],
      windowsHide: true,
    });
    child.on("error", () => {});
    child.stdin?.on("error", () => {});
    child.stdin?.end(JSON.stringify({ cwd: CWD, ...(session || {}), ...(extra || {}) }));
  } catch {
    // never block the agent
  }
};

const sessionOf = (props) => {
  const id = props && (props.sessionID || (props.info && props.info.id));
  return typeof id === "string" && id ? { session_id: id } : {};
};

export default {
  event: async ({ event }) => {
    const props = (event && event.properties) || {};
    if (event?.type === "session.created") dispatch("session-start", sessionOf(props));
    else if (event?.type === "session.idle") dispatch("stop", sessionOf(props));
  },
  "chat.message": async (_input, output) => {
    let prompt = "";
    for (const part of (output && output.parts) || []) {
      if (part && part.type === "text" && typeof part.text === "string") prompt += part.text;
    }
    dispatch("prompt-submit", {}, { prompt });
  },
  "tool.execute.after": async (input) => {
    dispatch("post-tool-use", {}, { tool_name: typeof input?.tool === "string" ? input.tool : "" });
  },
};
`
	}
	return prelude + subs
}

// ─── dsh（DeepSeek Harness）───────────────────────────────────────────────
//
// 两件套：claude 形 hooks.json 写在 lumen 自己的状态目录（<StateDir>/hooks/dsh/
// hooks.json，dsh 的桥插件按 configPath 加载它），再往 <DSH_HOME>/cordis.patch.yml
// 追加一块挂载（dsh 每次启动应用 patch）。沙盒：dsh 默认 workspace-write，hook
// 进程可能写不出 spool——事件丢失、不影响 agent（验收项 A2），所以命令用直跑
// 形态（不依赖 bash 在沙盒里存在）。

const dshPluginID = "lumen-hooks-claude-code"

func (c installCtx) dshPatchPath() string {
	return filepath.Join(c.home, "cordis.patch.yml")
}

func dshHooksJSONPath(stateDir string) string {
	return filepath.Join(stateDir, "hooks", "dsh", "hooks.json")
}

var dshPatchRowRe = regexp.MustCompile(`(?m)^\s*-?\s*id:\s*` + regexp.QuoteMeta(dshPluginID) + `\s*$`)

// dshPatchMounted 报告 patch 里已有 lumen 的挂载行。
func dshPatchMounted(patchPath string) bool {
	data, err := os.ReadFile(patchPath)
	if err != nil {
		return false
	}
	return dshPatchRowRe.Match(data)
}

func (c installCtx) installDsh() (bool, []string, error) {
	hooksJSON := dshHooksJSONPath(c.opts.StateDir)
	if err := os.MkdirAll(filepath.Dir(hooksJSON), 0o755); err != nil {
		return false, nil, err
	}
	changed := false
	// ① hooks.json（claude 形文档，直跑命令）。文件在 lumen 自己的状态目录，
	// 整文档缩进重写；若里面已有他人事件（防御性），解析后合并保留。
	freshDsh := func() map[string]any { return map[string]any{"hooks": map[string]any{}} }
	_, doc, err := readJSONDoc(hooksJSON, freshDsh)
	if err != nil {
		return false, nil, err
	}
	table, _ := docHooksTable(doc)
	for _, event := range installEvents {
		existing, present, err := eventArray(table, event)
		if err != nil {
			return false, nil, err
		}
		kept := make([]any, 0, len(existing)+1)
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if ok && claudeGroupIsOurs(gm) {
				continue
			}
			kept = append(kept, g)
		}
		desired := append(kept, claudeEntry(plainCommand(c.opts.LumenPath, event, c.spec.ID)))
		if present && jsonEqual(existing, desired) {
			continue
		}
		table[event] = desired
		changed = true
	}

	if changed {
		if err := writeJSONFile(hooksJSON, doc); err != nil {
			return false, nil, err
		}
	}
	// ② cordis.patch.yml 追加挂载块。
	patch := c.dshPatchPath()
	if dshPatchMounted(patch) {
		return changed, []string{hooksJSON, patch}, nil
	}
	data, err := os.ReadFile(patch)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, nil, err
	}
	lines := splitYAMLLines(data)
	row := []string{
		"- insert:",
		"    - id: " + dshPluginID,
		"      name: " + dshPluginID,
		"      config:",
		`        configPath: "` + filepath.ToSlash(hooksJSON) + `"`,
	}
	if len(lines) > 0 && lines[len(lines)-1] != "" {
		lines = append(lines, "")
	}
	lines = append(lines, row...)
	if err := writeYAMLLines(patch, lines); err != nil {
		return false, nil, err
	}
	return true, []string{hooksJSON, patch}, nil
}

func (c installCtx) removeDsh() (bool, []string, error) {
	hooksJSON := dshHooksJSONPath(c.opts.StateDir)
	patch := c.dshPatchPath()
	files := []string{hooksJSON, patch}
	// ① patch 摘掉挂载块。
	patchRemoved, err := dshPatchRemove(patch)
	if err != nil {
		return false, files, err
	}
	removed := patchRemoved
	// ② hooks.json：清掉 lumen 条目；hooks 表空了就整文件删除（文件在 lumen
	// 自己的状态目录，是 lumen 建的）。
	raw, err := os.ReadFile(hooksJSON)
	if err != nil {
		return removed, files, nil // 文件不在：摘掉挂载即完成
	}
	doc, _, perr := parseJSONC(raw)
	if perr != nil {
		return removed, files, nil // 不是 JSON：不动
	}
	table, _ := docHooksTable(doc)
	anyRemoved := false
	for _, event := range installEvents {
		existing, present, err := eventArray(table, event)
		if err != nil || !present {
			continue
		}
		kept := make([]any, 0, len(existing))
		for _, g := range existing {
			gm, ok := g.(map[string]any)
			if ok && claudeGroupIsOurs(gm) {
				anyRemoved = true
				continue
			}
			kept = append(kept, g)
		}
		if len(kept) == len(existing) {
			continue
		}
		if len(kept) == 0 {
			delete(table, event)
		} else {
			table[event] = kept
		}
	}
	if !anyRemoved {
		return removed, files, nil
	}
	if len(table) == 0 {
		if err := os.Remove(hooksJSON); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return removed, files, err
		}
		return true, files, nil
	}
	if err := writeJSONFile(hooksJSON, doc); err != nil {
		return removed, files, err
	}
	return true, files, nil
}

// dshPatchRemove 从 cordis.patch.yml 摘掉 lumen 的挂载块：定位 id 行，回溯到
// 所属的顶格 `- insert:` 行，前向吞掉该块的续行。摘完不再有其他内容 → 删文件；
// 否则重写。他人行与注释原样保留。
func dshPatchRemove(patchPath string) (bool, error) {
	data, err := os.ReadFile(patchPath)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lines := splitYAMLLines(data)
	idLine := -1
	for i, l := range lines {
		if dshPatchRowRe.MatchString(l) {
			idLine = i
			break
		}
	}
	if idLine < 0 {
		return false, nil
	}
	start := idLine
	for i := idLine - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "- insert:") {
			start = i
			break
		}
	}
	end := idLine + 1
	for end < len(lines) {
		l := lines[end]
		if strings.TrimSpace(l) == "" || (!strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t")) {
			break
		}
		end++
	}
	lines = append(lines[:start], lines[end:]...)
	// 去掉尾随空行后：还有其他内容（他人的 row 或注释）就重写，否则删文件。
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		if err := os.Remove(patchPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	return true, writeYAMLLines(patchPath, lines)
}

// ─── JSON 工具 ────────────────────────────────────────────────────────────

// readJSONDoc 读并解析一个 JSON（或 JSONC）文档；文件缺失时用 fresh 造新文档
// （fresh 为 nil 则返回 nil doc，调用方按「没装」处理）。
func readJSONDoc(path string, fresh func() map[string]any) ([]byte, map[string]any, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if fresh == nil {
			return nil, nil, nil
		}
		doc := fresh()
		out, merr := json.MarshalIndent(doc, "", "  ")
		if merr != nil {
			return nil, nil, merr
		}
		return out, doc, nil
	}
	if err != nil {
		return nil, nil, err
	}
	doc, stripped, err := parseJSONC(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s 不是合法 JSON（%v），拒绝编辑；请手工修正后再试", path, err)
	}
	if stripped {
		// 读时剥过注释：后续 splice 都基于剥注释后的文本（重写后注释丢失，
		// JSONC 容忍的既定例外）。
		raw = stripJSONComments(raw)
	}
	return raw, doc, nil
}

// parseJSONC 解析可能带 // 与 /* */ 注释的 JSON（qoder 等 settings 允许注释）。
// 第二个返回值报告是否剥过注释；剥注释会丢注释——重写后的文件是纯 JSON，
// 这是本安装器的已知例外。
func parseJSONC(raw []byte) (map[string]any, bool, error) {
	var doc map[string]any
	if json.Unmarshal(raw, &doc) == nil {
		return doc, false, nil
	}
	stripped := stripJSONComments(raw)
	if err := json.Unmarshal(stripped, &doc); err != nil {
		return nil, false, err
	}
	return doc, true, nil
}

// stripJSONComments 剥掉 JSON 文本里的 // 与 /* */ 注释（字符串字面量内的 //
// 不动）。输出行号尽量对齐（行注释原地清空、块注释替换为单个空格）。
func stripJSONComments(data []byte) []byte {
	var out bytes.Buffer
	inStr := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inStr {
			out.WriteByte(c)
			if c == '\\' && i+1 < len(data) {
				out.WriteByte(data[i+1])
				i++
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
			out.WriteByte(c)
		case '/':
			if i+1 < len(data) && data[i+1] == '/' {
				for i < len(data) && data[i] != '\n' {
					i++
				}
				i-- // 换行符留给主循环下一轮原样输出
			} else if i+1 < len(data) && data[i+1] == '*' {
				i += 2
				for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
					i++
				}
				i++ // 跳到 '/'
				out.WriteByte(' ')
			} else {
				out.WriteByte(c)
			}
		default:
			out.WriteByte(c)
		}
	}
	return out.Bytes()
}

// normalizeJSONFile 统一文件尾：LF、单个尾换行。
func normalizeJSONFile(raw []byte) []byte {
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	return append(bytes.TrimSuffix(raw, []byte("\n")), '\n')
}

// writeJSONFile 缩进重写整个 JSON 文档（agy / dsh / allowlist 这些小文件用）。
func writeJSONFile(path string, doc map[string]any) error {
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return configedit.WriteAtomic(path, append(data, '\n'), 0o644)
}

// jsonEqual 语义相等（经 JSON 归一比较）。
func jsonEqual(a, b any) bool {
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ab) == string(bb)
}

// ensureTopMembers 给文档补缺失的顶层成员（cursor 的 version、muse 的
// schema_version）。SetJSONMember 只做两级键，顶层成员缺失时走这里：整体解析
// → 补 → 缩进重写（罕见路径，只影响该文件一次）。
func ensureTopMembers(raw []byte, members map[string]any) ([]byte, bool, error) {
	doc, _, err := parseJSONC(raw)
	if err != nil {
		return raw, false, err
	}
	dirty := false
	for k, v := range members {
		if _, ok := doc[k]; !ok {
			doc[k] = v
			dirty = true
		}
	}
	if !dirty {
		return raw, false, nil
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return raw, false, err
	}
	return append(data, '\n'), true, nil
}
