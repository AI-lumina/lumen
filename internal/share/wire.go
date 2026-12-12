package share

import "slices"

// 设备与清单的 wire 类型（设计文档 §5、§7.2、§7.5、§8）。

// DeviceInfo 是登记设备时报上来的信息（POST /api/device/register）。
type DeviceInfo struct {
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Version        string   `json:"version"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
}

// Device 是服务端返回的设备记录。
type Device struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Version        string   `json:"version"`
	Agents         []string `json:"agents"`
	CatalogEnabled bool     `json:"catalogEnabled"`
	AutoSyncOwn    bool     `json:"autoSyncOwn"`
	LastSeenAt     int64    `json:"lastSeenAt"`
	CreatedAt      int64    `json:"createdAt"`
}

// CatalogItem 是设备清单里的一条。只有元数据（设计文档 §7.2）：args、url、
// env 与 header 的值不上报，它们只在用户开启分享之后的草稿里上传。
type CatalogItem struct {
	Key        string   `json:"key"`                 // 设备内唯一：skill 是真实路径，mcp 是 <agent>/<name>
	Name       string   `json:"name"`                // 目录名或 server 名
	ContentSHA string   `json:"contentSha"`          // skill：文件清单的指纹；mcp：换成密钥槽之后的定义的指纹
	Agents     []string `json:"agents"`              // 哪些 agent 能看到它
	NameClash  bool     `json:"nameClash,omitempty"` // 另有一份不同内容的同名条目
	// Problem 非空表示这个条目进不了清单（目录里有链接、超过体积上限……）。
	// 列出它只为让用户在网页上看到原因：此时 ContentSHA 为空，不能发起发布。
	Problem string `json:"problem,omitempty"`

	// skill
	Description string `json:"description,omitempty"`
	Size        int64  `json:"size,omitempty"`
	FileCount   int    `json:"fileCount,omitempty"`

	// mcp
	Transport   string   `json:"transport,omitempty"`
	Command     string   `json:"command,omitempty"`     // 只报可执行文件名
	Secrets     []string `json:"secrets,omitempty"`     // 密钥槽名
	HasLeftover bool     `json:"hasLeftover,omitempty"` // 有像密钥、却没有任何规则能把它变成槽的值
	LocalOnly   bool     `json:"localOnly,omitempty"`   // 仅本机可用：地址是回环地址，或命令是绝对路径（MCPLocalOnly）
}

// CatalogReport 是设备整体上报的清单（PUT /api/device/catalog）。两个切片由
// library.Scan 保证非 nil 且有序，所以指纹是确定的。
type CatalogReport struct {
	Skills []CatalogItem `json:"skills"`
	MCPs   []CatalogItem `json:"mcps"`
}

// SHA 是清单的指纹：规范化的内容。清单没变就不必再上报。
func (r CatalogReport) SHA() string {
	b, err := canonicalJSON(r)
	if err != nil {
		return ""
	}
	return sha256Hex(b)
}

// 指令（GET /api/device/jobs 的响应）。S2 起返回 pending 的 prepare 指令；
// Revoked/Updates 在 S3 之前保持为空。类型一次定义好，后面的里程碑不再改。

// LongPollHeader 是服务端支持等待式取指令（GET /api/device/jobs?wait=N）时带的
// 响应头。设备端据它判断服务端认不认 wait：旧服务端忽略 wait、立刻返回。
const LongPollHeader = "X-Lumen-Long-Poll"

// Job 是服务端下发给设备的一条指令。只带分享的 ID 与版本号，不带内容；
// ItemKey 是例外（主设计 §10 有意为之）：prepare 要按它定位设备上的真实文件。
type Job struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"` // prepare | install | uninstall
	ShareID string `json:"shareId"`
	Version int    `json:"version,omitempty"`
	DraftID string `json:"draftId,omitempty"`
	ItemKey string `json:"itemKey,omitempty"` // prepare：设备上的真实路径或 <agent>/<name>
	// TargetKind 是 prepare 的打包目标（skill|mcp，取自草稿行）：客户端按它
	// 分流打包路径，不从 itemKey 形状猜——冒烟发现两边的隐式约定不一致
	// （扫描端 <agent>/<name>，打包端 mcp/<agent>/<name>），MCP prepare 全挂。
	TargetKind string `json:"targetKind,omitempty"`
	Reason     string `json:"reason,omitempty"` // uninstall：user 或 revoked
}

// ShareRef 指向一个分享。
type ShareRef struct {
	Kind    string `json:"kind"`
	ShareID string `json:"shareId"`
}

// UpdateRef 是有更新版本的分享。
type UpdateRef struct {
	ShareRef
	Version int `json:"version"`
}

// JobsResponse 是 GET /api/device/jobs 的响应：待执行的指令、本机已装但已经
// 不可见的分享、有更新版本的分享。
type JobsResponse struct {
	Jobs    []Job       `json:"jobs"`
	Revoked []ShareRef  `json:"revoked"`
	Updates []UpdateRef `json:"updates"`
}

// JobResult 是设备回报的指令结果（POST /api/device/jobs/{id}/result）。
// Status 取值见主设计 §7.5，合法性以 JobStatuses 为准。
type JobResult struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// JobStatuses 是设备可回报的合法结果状态（主设计 §7.5）。
var JobStatuses = []string{"ok", "needs_secret", "conflict", "unsupported", "failed"}

// ValidJobStatus 报告 status 是否合法。
func ValidJobStatus(s string) bool { return slices.Contains(JobStatuses, s) }

// 安装侧（S3）：设备上报本机安装状态、按版本取定义、按 ID 查指令状态。

// InstallStates 是设备能上报的安装状态（device_installs.state 的 CHECK 白名单，
// 迁移 0002）。上报与记账都以它为准。
var InstallStates = []string{"ok", "partial", "modified", "missing", "needs_secret", "conflict", "source_revoked"}

// ValidInstallState 报告 state 是否合法。
func ValidInstallState(s string) bool { return slices.Contains(InstallStates, s) }

// InstallReport 是设备上报的一条本机安装状态（PUT /api/device/installs）。
type InstallReport struct {
	ShareID string   `json:"shareId"`
	Version int      `json:"version"`
	State   string   `json:"state"`
	Agents  []string `json:"agents"`
	Detail  string   `json:"detail,omitempty"`
}

// ShareVersion 是一个分享版本的完整定义（GET /api/shares/{kind}/{id}/versions/{v}）。
// 设备装 MCP 时从这里取定义（含密钥槽），装 skill 时用它核对 archive_sha 与密钥
// 槽清单。Definition 是原始 JSON：skill 是 SkillManifest，MCP 是 MCPSpec。
type ShareVersion struct {
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Version    int      `json:"version"`
	ContentSHA string   `json:"contentSha"`
	ArchiveSHA string   `json:"archiveSha,omitempty"` // 仅 skill
	Definition string   `json:"definition"`
	Secrets    []string `json:"secrets"`
	Size       int64    `json:"size"`
	// LocalOnly：仅本机可用的 MCP（share.MCPLocalOnly 按定义算出，服务端填）。
	// 导入确认框看不到设备清单，靠它提醒「装到别的设备上大概率不能用」。
	LocalOnly bool `json:"localOnly,omitempty"`
}

// DeviceJobStatus 是一条指令的状态（GET /api/jobs/{id}，前端导入轮询用）。
type DeviceJobStatus struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	ShareID string `json:"shareId"`
	State   string `json:"state"`            // pending|done|failed|expired
	Status  string `json:"status,omitempty"` // 设备回报的结果状态（done 时有）
	Detail  string `json:"detail,omitempty"`
}

// ShareRow 是分享列表行：含发布者用户名（资源库共享列表的 @username）。
// wire 是这组 JSON 标签的唯一事实源——服务端 db 层以类型别名引用它，
// CLI 的分享列表解码与前端 types.ts 都以这里为准。
type ShareRow struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Name           string `json:"name"`
	OwnerID        string `json:"-"`
	OwnerUsername  string `json:"ownerUsername"`
	Visibility     string `json:"visibility"`
	Shared         bool   `json:"shared"`
	CurrentVersion int    `json:"currentVersion"`
	// ContentSHA 是当前版本的内容指纹：网页靠它判断设备上这一份是不是已经发过
	// （一致 = 已是最新，不一致 = 可以发新版本）。还没有已发布的版本时为空。
	ContentSHA string `json:"contentSha,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
}
