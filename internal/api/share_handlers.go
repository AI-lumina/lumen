package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
	"lumen/internal/redact"
	"lumen/internal/share"
)

// 设备与清单的端点（设计文档 2026-11-27-lumen-share-design.md §8）。
// 发布、安装、卸载的端点在后面的里程碑里加。

// 清单的规模上限：一个用户能登记的条目数、名字的长度、条目 Key 的长度。
const (
	maxCatalogItems = 2000
	maxDeviceName   = 100
	maxCatalogKey   = 512
)

// handleDeviceRegister 登记或更新设备（POST /api/device/register，只认 Bearer）。
// 设备按当前 token 的哈希定位：一个 token 永远对应一台设备。
func (s *Server) handleDeviceRegister(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in share.DeviceInfo
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !validDeviceInfo(in) {
		writeErr(w, 400, "bad_request")
		return
	}
	dev, err := s.DB.UpsertDevice(UserFrom(r).ID, SessionHashFrom(r), db.DeviceUpsert{
		Name:           in.Name,
		Platform:       in.Platform,
		Version:        in.Version,
		Agents:         in.Agents,
		CatalogEnabled: in.CatalogEnabled,
	})
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"device": dev})
}

// validDeviceInfo 校验登记信息：名字与平台非空且不太长，版本有限长（它会被
// 原样回显在设备列表里，不设上限的话一个畸形的登记就能撑爆每个列表响应），
// agent 只能是受支持的。
func validDeviceInfo(in share.DeviceInfo) bool {
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > maxDeviceName ||
		in.Platform == "" || len(in.Platform) > 32 || len(in.Version) > 64 {
		return false
	}
	for _, a := range in.Agents {
		if !slices.Contains(share.SupportedAgents, a) {
			return false
		}
	}
	return true
}

// handleDeviceJobs 取指令（GET /api/device/jobs，只认 Bearer）：该设备的全部
// pending 指令（DB 层先做过期清扫），顺带刷新设备的最近在线时间。撤销与更新
// 提醒（Revoked/Updates）S2 还是空列表——安装侧在 S3 接。
//
// 等待式（?wait=N 秒）：没有指令时不立刻回空，把请求挂起到指令出现——网页点了
// 分享/导入/卸载之后，设备不用等下一轮 60 秒的取指令循环。响应头
// share.LongPollHeader 告诉设备这个服务端认 wait。
func (s *Server) handleDeviceJobs(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	// 节流刷新设备在线时间：60s 内已刷新过的跳过写盘，避免长轮询周期性空转触发 SQLite 写锁。
	if time.Now().UnixMilli()-dev.LastSeenAt >= 60_000 {
		if err := s.DB.TouchDevice(dev.ID); err != nil {
			writeErr(w, 500, "internal")
			return
		}
	}
	if wait := jobWait(r); wait > 0 {
		w.Header().Set(share.LongPollHeader, "1")
		s.waitForJob(r.Context(), dev.ID, wait)
	}
	jobs, err := s.DB.ListPendingJobs(dev.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	out := make([]share.Job, 0, len(jobs))
	for _, j := range jobs {
		// prepare：TargetKind 是打包目标（草稿行的 kind），客户端按它分流打包
		// 路径；install/uninstall：TargetKind 是分享行的 kind（S3 计划修订的
		// ShareKind 返工点）——指令本身不带内容也不带 kind，客户端按它分流
		// 安装路径；分享行已删时为空串，客户端按坏指令终态失败。
		targetKind := j.DraftKind
		if j.Kind != "prepare" {
			targetKind = j.ShareKind
		}
		out = append(out, share.Job{
			ID:         j.ID,
			Kind:       j.Kind,
			ShareID:    j.ShareID,
			Version:    j.Version, // install/uninstall：目标版本（冒烟抓到的缺失通道）
			DraftID:    j.DraftID,
			ItemKey:    j.ItemKey, // prepare：客户端按它定位本机文件（主设计 §10）
			TargetKind: targetKind,
		})
	}
	// revoked：本机已装、但已对该用户不可见的分享（S3，§7.5）。派生查询复用
	// 唯一谓词取反（db.ListRevokedForDevice）；updates 仍回空（自动更新是 S4）。
	revoked, err := s.DB.ListRevokedForDevice(dev.ID, dev.UserID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	refs := make([]share.ShareRef, 0, len(revoked))
	for _, id := range revoked {
		refs = append(refs, share.ShareRef{ShareID: id})
	}
	writeJSON(w, 200, share.JobsResponse{
		Jobs:    out,
		Revoked: refs,
		Updates: []share.UpdateRef{},
	})
}

// maxJobWait 是等待式取指令一次最多挂起多久：给反向代理常见的 60 秒读超时
// 留足余量。jobWaitTick 是多实例保底复查间隔（单实例由进程内 DeviceJobCh 即时唤醒）。
const (
	maxJobWait  = 25 * time.Second
	jobWaitTick = 5 * time.Second
)

// jobWait 解析 ?wait=N（整秒）：没有、不是整数或不是正数都按不等待；超过上限
// 截到上限。
func jobWait(r *http.Request) time.Duration {
	n, err := strconv.Atoi(r.URL.Query().Get("wait"))
	if err != nil || n <= 0 {
		return 0
	}
	if d := time.Duration(n) * time.Second; d < maxJobWait {
		return d
	}
	return maxJobWait
}

// waitForJob 在没有待取指令时把请求挂起，直到指令出现、wait 用完或客户端断开。
// 单实例由 DB.DeviceJobCh 在建指令时微秒级即时唤醒（空转期 0 次 DB 轮询）；同时保留
// 5 秒保底复查以兼容多实例共享库或外部直接写库场景。
func (s *Server) waitForJob(ctx context.Context, deviceID string, wait time.Duration) {
	deadline := time.Now().Add(wait)
	for {
		// 先拿通知通道再查库，消除「查完空、入队通知已发、再进入 select」的竞态窗口。
		notify := s.DB.DeviceJobCh(deviceID)
		pending, err := s.DB.HasPendingJob(deviceID)
		if err != nil || pending {
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return
		}
		if remaining > jobWaitTick {
			remaining = jobWaitTick
		}
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-notify:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// handleJobResult 设备回报指令结果（POST /api/device/jobs/{id}/result，只认
// Bearer）。重复回报无副作用（DB 层只接受 pending 状态的更新）。
// 只有指令所属的设备可回报：SessionHashFrom 定位设备 → 校验指令属于它；
// 别人的指令与不存在的指令都 404，不泄露存在性（与 ownedDevice 同一语义）。
func (s *Server) handleJobResult(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	jobID := chi.URLParam(r, "id")
	job, err := s.DB.GetJob(jobID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if job.DeviceID != dev.ID {
		writeErr(w, 404, "not_found")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in share.JobResult
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !share.ValidJobStatus(in.Status) {
		writeErr(w, 400, "bad_request")
		return
	}
	if err := s.DB.SetJobResult(jobID, in.Status, in.Detail); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// validCatalogRow 是 E12 的行校验（设计增补 2026-11-28 §4）：清单行的 meta
// 必须是合法 JSON 且非空对象，name 非空。S1 时 DB 层原样保存；S2 起由 API 层
// 校验，坏行拒绝整批上报。meta 由本层对整条目 marshal 得出，正常路径恒合法；
// 校验是留给 wire 形态演变后的不变量锚点（DB 层注释的同款承诺）。
func validCatalogRow(name, meta string) bool {
	if name == "" {
		return false
	}
	var v any
	if err := json.Unmarshal([]byte(meta), &v); err != nil {
		return false
	}
	obj, ok := v.(map[string]any)
	return ok && len(obj) > 0
}

// handleDeviceCatalog 整体替换设备的清单（PUT /api/device/catalog，只认 Bearer）。
func (s *Server) handleDeviceCatalog(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var rep share.CatalogReport
	if err := json.NewDecoder(r.Body).Decode(&rep); err != nil ||
		len(rep.Skills)+len(rep.MCPs) > maxCatalogItems {
		writeErr(w, 400, "bad_request")
		return
	}
	rows := make([]db.CatalogRow, 0, len(rep.Skills)+len(rep.MCPs))
	// seen 挡住同一份报告里的重复 Key：device_catalog 的主键是 (device_id, kind,
	// item_key)，不挡的话重复会撞主键、被误报成 500——那是服务端的错，不是客户端的。
	seen := make(map[string]bool, len(rep.Skills)+len(rep.MCPs))
	for _, group := range []struct {
		kind  string
		items []share.CatalogItem
	}{{share.KindSkill, rep.Skills}, {share.KindMCP, rep.MCPs}} {
		for _, item := range group.items {
			meta, err := json.Marshal(item)
			if err != nil || item.Key == "" || item.Name == "" ||
				len(item.Key) > maxCatalogKey || len(item.Name) > share.MaxNameLen {
				writeErr(w, 400, "bad_request")
				return
			}
			// E12：行校验（meta 合法 JSON 且非空对象、name 非空），坏行整批 400。
			if !validCatalogRow(item.Name, string(meta)) {
				writeErr(w, 400, "bad_catalog_row")
				return
			}
			key := group.kind + "\x00" + item.Key
			if seen[key] {
				writeErr(w, 400, "bad_request")
				return
			}
			seen[key] = true
			rows = append(rows, db.CatalogRow{
				Kind: group.kind, ItemKey: item.Key, Name: item.Name,
				ContentSHA: item.ContentSHA, Meta: string(meta),
			})
		}
	}
	if err := s.DB.ReplaceCatalog(dev.ID, rows); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// registeredDevice 取当前 token 对应的设备；没登记过返回 false 并写好响应。
// 客户端总是先登记再来，走到这里的是顺序错了的请求。
func (s *Server) registeredDevice(w http.ResponseWriter, r *http.Request) (*db.Device, bool) {
	dev, err := s.DB.DeviceBySession(SessionHashFrom(r))
	if errors.Is(err, db.ErrNotFound) {
		writeErr(w, 404, "device_not_registered")
		return nil, false
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return nil, false
	}
	return dev, true
}

// catalogDeviceRef 是清单条目在一台设备上的位置：发布时据此告诉那台设备读哪里。
type catalogDeviceRef struct {
	DeviceID string `json:"deviceId"`
	ItemKey  string `json:"itemKey"`
}

// catalogEntry 是归并之后的一个清单条目。
type catalogEntry struct {
	Name        string   `json:"name"`
	ContentSHA  string   `json:"contentSha"`
	ValidName   bool     `json:"validName"` // 名字能否用于分享
	NameClash   bool     `json:"nameClash"` // 某台设备上另有同名而不同内容的条目
	Description string   `json:"description,omitempty"`
	Size        int64    `json:"size,omitempty"`
	FileCount   int      `json:"fileCount,omitempty"`
	Transport   string   `json:"transport,omitempty"`
	Command     string   `json:"command,omitempty"`
	Secrets     []string `json:"secrets,omitempty"`
	HasLeftover bool     `json:"hasLeftover,omitempty"`
	// LocalOnly：仅本机可用的 MCP（回环地址、绝对路径的命令）。哪台设备上的
	// 定义是这样的就标上——清单行据此提醒。
	LocalOnly bool `json:"localOnly,omitempty"`
	// Problem：这个条目进不了清单的原因（目录里有链接、超过体积上限……）。
	// 列出它只为让用户看到原因；没有内容指纹，不能发起发布。
	Problem string             `json:"problem,omitempty"`
	Devices []catalogDeviceRef `json:"devices"` // 同一份内容在哪几台设备上
}

// catalogView 是"我的清单"：我的设备，加上它们上报的 skill 与 MCP。
type catalogView struct {
	Devices []db.Device    `json:"devices"`
	Skills  []catalogEntry `json:"skills"`
	MCPs    []catalogEntry `json:"mcps"`
}

// handleShareCatalog 返回"我的清单"（GET /api/shares/catalog）：当前用户的设备与
// 清单，跨设备归并——种类、名字、指纹都相同的条目只有一个，Devices 列出它在
// 哪几台设备上。只看得到自己的设备。
func (s *Server) handleShareCatalog(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	devices, err := s.DB.ListDevices(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	// 关了清单上报的设备不再上传，库里留着的是它上次的快照：归并视图不列
	// （F9）。清单行按 (kind, name, 指纹, 设备, 位置) 排好回来，归并的先后
	// 就此确定（G6）。
	entries, err := s.DB.ListCatalogMerged(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	view := catalogView{Devices: devices, Skills: []catalogEntry{}, MCPs: []catalogEntry{}}
	order := make(map[string]int, len(devices)) // 设备在列表里的位置：最近在线的在前
	for i, d := range devices {
		order[d.ID] = i
	}
	index := map[string]int{} // 内容键 → 在 Skills 或 MCPs 里的下标
	for _, e := range entries {
		var item share.CatalogItem
		if err := json.Unmarshal([]byte(e.Meta), &item); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		list := &view.Skills
		if e.Kind == share.KindMCP {
			list = &view.MCPs
		}
		// 进不了清单的条目没有内容指纹可归并，而且每台设备上的原因未必一样：
		// 按设备和条目各列一条。
		key := e.Kind + "\x00" + e.ContentSHA + "\x00" + e.Name
		if item.Problem != "" {
			key += "\x00" + e.DeviceID + "\x00" + e.ItemKey
		}
		i, ok := index[key]
		if !ok {
			i = len(*list)
			index[key] = i
			*list = append(*list, catalogEntry{
				Name:       e.Name,
				ContentSHA: e.ContentSHA,
				ValidName:  share.ValidName(e.Name),
				Problem:    item.Problem,
			})
		}
		entry := &(*list)[i]
		// 同一份内容的元数据在任何设备上都相同；万一哪台报得不全，用别的设备补上。
		// 设备的先后取决于 ID，所以不能只认第一台。
		if entry.Description == "" {
			entry.Description = item.Description
		}
		if entry.Size == 0 {
			entry.Size = item.Size
		}
		if entry.FileCount == 0 {
			entry.FileCount = item.FileCount
		}
		if entry.Transport == "" {
			entry.Transport = item.Transport
		}
		if entry.Command == "" {
			entry.Command = item.Command
		}
		if len(entry.Secrets) == 0 {
			entry.Secrets = item.Secrets
		}
		entry.HasLeftover = entry.HasLeftover || item.HasLeftover
		entry.NameClash = entry.NameClash || item.NameClash
		entry.LocalOnly = entry.LocalOnly || item.LocalOnly
		entry.Devices = append(entry.Devices, catalogDeviceRef{DeviceID: e.DeviceID, ItemKey: e.ItemKey})
	}
	// 设备按"最近在线的在前"排：发布时默认取第一台。同一台设备上有几份时按
	// 设备上的位置排——SortFunc 不保证稳定，并列时的先后得自己定。
	for _, list := range [][]catalogEntry{view.Skills, view.MCPs} {
		for i := range list {
			slices.SortFunc(list[i].Devices, func(a, b catalogDeviceRef) int {
				if c := order[a.DeviceID] - order[b.DeviceID]; c != 0 {
					return c
				}
				return strings.Compare(a.ItemKey, b.ItemKey)
			})
		}
	}
	writeJSON(w, 200, view)
}

// handleListMyDevices 列出我的设备（GET /api/devices），最近在线的在前。
func (s *Server) handleListMyDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.DB.ListDevices(UserFrom(r).ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"devices": devices})
}

// handleUpdateDevice 改设备的名字或自动同步开关（PUT /api/devices/{id}）。
// 请求体里没带的字段不动。
func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.ownedDevice(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Name        *string `json:"name"`
		AutoSyncOwn *bool   `json:"autoSyncOwn"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	if in.Name != nil && (strings.TrimSpace(*in.Name) == "" || len(*in.Name) > maxDeviceName) {
		writeErr(w, 400, "bad_request")
		return
	}
	updated, err := s.DB.UpdateDevice(dev.ID, in.Name, in.AutoSyncOwn)
	if errors.Is(err, db.ErrNotFound) { // GetDevice 与写之间被并发删除：按不存在算
		writeErr(w, 404, "not_found")
		return
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"device": updated})
}

// handleDeleteDevice 移除设备（DELETE /api/devices/{id}）。清单、安装状态与
// 指令随外键级联删除；那台机器上已经装好的东西不受影响。
func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.ownedDevice(w, r)
	if !ok {
		return
	}
	if err := s.DB.DeleteDevice(dev.ID); err != nil {
		if errors.Is(err, db.ErrNotFound) { // GetDevice 与删之间被并发删除：目标已没了
			writeErr(w, 404, "not_found")
			return
		}
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ownedDevice 取当前用户名下的设备。别人的设备与不存在的设备都返回 404，
// 不泄露存在性。
func (s *Server) ownedDevice(w http.ResponseWriter, r *http.Request) (*db.Device, bool) {
	dev, err := s.DB.GetDevice(chi.URLParam(r, "id"))
	if errors.Is(err, db.ErrNotFound) || (err == nil && dev.UserID != UserFrom(r).ID) {
		writeErr(w, 404, "not_found")
		return nil, false
	}
	if err != nil {
		writeErr(w, 500, "internal")
		return nil, false
	}
	return dev, true
}

// ---- S2 发布（设计文档 §7.4、§8）：prepare、草稿、发布、列表、详情、开关 ----

// maxDraftBody 是草稿上传的 multipart 上限：20MB 的包 + 表单余量。
const maxDraftBody = 25 << 20

// handleSharePrepare 网页（cookie/Bearer）：开启分享或发新版本——为
// （设备, 条目）建 prepare 指令与 pending 草稿。幂等：复用进行中的草稿。
func (s *Server) handleSharePrepare(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	user := UserFrom(r)
	var in struct {
		Kind     string `json:"kind"`
		DeviceID string `json:"deviceId"`
		ItemKey  string `json:"itemKey"`
		ShareID  string `json:"shareId,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil ||
		(in.Kind != share.KindSkill && in.Kind != share.KindMCP) ||
		in.DeviceID == "" || in.ItemKey == "" {
		writeErr(w, 400, "bad_request")
		return
	}
	jobID, draftID, err := s.DB.CreatePrepareJob(user.ID, in.DeviceID, in.ShareID, in.Kind, in.ItemKey)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"jobId": jobID, "draftId": draftID})
}

// writeDBErr 把 db 层哨兵映射为 HTTP 状态码（哨兵注释里的映射建议）。
func writeDBErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrNotFound):
		writeErr(w, 404, "not_found")
	case errors.Is(err, db.ErrNotAllowed):
		writeErr(w, 403, "not_allowed")
	case errors.Is(err, db.ErrBadRequest):
		writeErr(w, 400, "bad_request")
	case errors.Is(err, db.ErrContentUnchanged):
		writeErr(w, 409, "content_unchanged")
	case errors.Is(err, db.ErrNameInUse):
		writeErr(w, 409, "name_in_use")
	case errors.Is(err, db.ErrCatalogMismatch):
		writeErr(w, 409, "catalog_mismatch")
	case errors.Is(err, db.ErrDraftNotReady):
		writeErr(w, 409, "draft_not_ready")
	case errors.Is(err, db.ErrBadVisibility):
		writeErr(w, 400, "bad_visibility")
	default:
		writeErr(w, 500, "internal")
	}
}

// handleDraftUpload 设备上传打包好的草稿（只认 Bearer；主设计 §8）。
// multipart 字段：kind、name、contentSha、definition（JSON）、secrets（JSON 数组：
// MCP 是槽名清单、skill 必须是空数组——打包时密钥命中是阻断不是转槽）、
// archiveSha（skill）+ 文件字段 archive（仅 skill）。size 与 fileCount 是客户端
// 协议字段、服务端不读（drafts 表无对应列，size 在发布时从 manifest 求和）。
// 服务端纵深：解包逐文件再跑一次 redact 扫描（§10.4），客户端被绕过也拦得住。
func (s *Server) handleDraftUpload(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	draftID := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxDraftBody)
	if err := r.ParseMultipartForm(maxDraftBody); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	draft, err := s.DB.GetDraft(draftID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	// 草稿必须属于这台设备（所有者 + 来源设备一致）
	if draft.OwnerID != dev.UserID || draft.DeviceID != dev.ID {
		writeErr(w, 403, "not_allowed")
		return
	}
	if draft.State != "pending" {
		writeErr(w, 409, "draft_not_pending")
		return
	}
	kind := r.FormValue("kind")
	name := r.FormValue("name")
	contentSha := r.FormValue("contentSha")
	definition := r.FormValue("definition")
	secretsRaw := r.FormValue("secrets")
	if kind != draft.Kind || name != draft.Name || contentSha != deref(draft.ContentSHA) {
		writeErr(w, 400, "mismatch")
		return
	}

	switch kind {
	case share.KindSkill:
		file, _, err := r.FormFile("archive")
		if err != nil {
			writeErr(w, 400, "archive_required")
			return
		}
		defer file.Close()
		archive, err := io.ReadAll(file)
		if err != nil {
			writeErr(w, 400, "archive_read")
			return
		}
		entries, contents, err := share.InspectArchive(archive)
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": "archive_invalid", "detail": err.Error()})
			return
		}
		// 与清单逐条比对
		var manifest share.SkillManifest
		if err := json.Unmarshal([]byte(definition), &manifest); err != nil {
			writeErr(w, 400, "bad_definition")
			return
		}
		if !share.ValidName(manifest.Name) || manifest.Name != name {
			writeErr(w, 400, "bad_name")
			return
		}
		if manifest.ContentSHA() != contentSha {
			writeErr(w, 400, "content_sha_mismatch")
			return
		}
		if len(entries) != len(manifest.Files) {
			writeErr(w, 400, "manifest_mismatch")
			return
		}
		for i, e := range entries {
			f := manifest.Files[i]
			if e.Path != f.Path || e.SHA256 != f.SHA256 || e.Size != f.Size || e.Executable != f.Executable {
				writeErr(w, 400, "manifest_mismatch")
				return
			}
			// 纵深扫描：命中即阻止（客户端已拦过一次，这里是第二道闸）。
			// 一个文件命中就整体拒绝（全有或全无，不落任何东西）；
			// 错误体只给文件路径，不给命中值。
			if hits := redact.MatchFileBytes(e.Path, contents[e.Path]); len(hits) > 0 {
				writeJSON(w, 400, map[string]string{
					"error":  "blocked_by_redact",
					"detail": e.Path,
				})
				return
			}
		}
		// secrets 元数据锁定为空（§7.3：skill 打包不提取密钥槽，命中即阻断）。
		// 设备被绕过时也不能借这个字段把密钥值夹带进 share_versions.secrets——
		// 那会被 handleShareDetail 回显给每个查看者，正是纵深扫描要挡的威胁。
		var skillSlots []string
		if err := json.Unmarshal([]byte(secretsRaw), &skillSlots); err != nil {
			writeErr(w, 400, "bad_secrets")
			return
		}
		if len(skillSlots) != 0 {
			writeErr(w, 400, "secrets_mismatch")
			return
		}
		archiveSHA := sha256HexOfBytes(archive)
		if r.FormValue("archiveSha") != archiveSHA {
			writeErr(w, 400, "archive_sha_mismatch")
			return
		}
		// 包落到 blob 目录（内容寻址；S3 安装时从这里下载；与 transcript blob
		// 同目录：archive_sha 同时是 blobs 主键，主设计 §5）
		if err := s.storeBlobBytes(archiveSHA, archive); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		if err := s.DB.SetDraftReady(draftID, contentSha, archiveSHA, definition, secretsRaw,
			int64(len(archive)), int64(len(entries))); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})

	case share.KindMCP:
		var spec share.MCPSpec
		if err := json.Unmarshal([]byte(definition), &spec); err != nil {
			writeErr(w, 400, "bad_definition")
			return
		}
		if !share.ValidName(spec.Name) || spec.Name != name {
			writeErr(w, 400, "bad_name")
			return
		}
		switch spec.Transport {
		case share.TransportStdio, share.TransportHTTP, share.TransportSSE:
		default:
			writeErr(w, 400, "bad_transport")
			return
		}
		if spec.ContentSHA() != contentSha {
			writeErr(w, 400, "content_sha_mismatch")
			return
		}
		// 槽一致性：definition 里出现的每个 {{lumen-secret:X}} 都在 secrets 清单
		// 里，反之亦然（leftover 的"阻止"发生在客户端，服务端拿不到原始值）
		var slots []string
		if err := json.Unmarshal([]byte(secretsRaw), &slots); err != nil {
			writeErr(w, 400, "bad_secrets")
			return
		}
		if !sameStrings(collectSlots(spec), slots) {
			writeErr(w, 400, "secrets_mismatch")
			return
		}
		if err := s.DB.SetDraftReady(draftID, contentSha, "", definition, secretsRaw, 0, 0); err != nil {
			writeErr(w, 500, "internal")
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		writeErr(w, 400, "bad_request")
	}
}

// collectSlots 收集中立定义里出现的全部密钥槽名。
func collectSlots(spec share.MCPSpec) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		if slot, ok := share.SecretSlot(v); ok && !seen[slot] {
			seen[slot] = true
			out = append(out, slot)
		}
	}
	for _, a := range spec.Args {
		add(a)
	}
	for _, v := range spec.Env {
		add(v)
	}
	for _, v := range spec.Headers {
		add(v)
	}
	add(spec.URL)
	return out
}

// sameStrings 判断两个槽名集合是否相同（个数相等 + 互为子集，顺序无关）。
func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, s := range a {
		set[s] = true
	}
	for _, s := range b {
		if !set[s] {
			return false
		}
	}
	return true
}

// deref 解引用 *string，nil 记空串（draft 的可空列在 pending 时的比对）。
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sha256HexOfBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// handleDraftPublish 草稿确认发布（网页；发布者本人）。
func (s *Server) handleDraftPublish(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	draftID := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Visibility string `json:"visibility"`
		// Replace 是对「同名替换」的确认：草稿不带 shareId、发布者却已分享过同名
		// 且内容不同的一份时，发布等于把它换成新版本，要先得到 409 name_in_use
		// 再带着 replace 重发。
		Replace bool `json:"replace"`
	}
	// 解码失败与显式空串同路：body 缺省、显式 "" 都取缺省 team（主设计 §7.4）。
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		in.Visibility = ""
	}
	if in.Visibility == "" {
		in.Visibility = "team"
	}
	draft, err := s.DB.GetDraft(draftID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if draft.OwnerID != user.ID {
		writeErr(w, 403, "not_allowed")
		return
	}
	if err := s.DB.PublishDraft(draftID, in.Visibility, time.Now().UnixMilli(), in.Replace); err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleDraftDiscard 放弃草稿（网页；发布者本人）。
func (s *Server) handleDraftDiscard(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	draftID := chi.URLParam(r, "id")
	draft, err := s.DB.GetDraft(draftID)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if draft.OwnerID != user.ID {
		writeErr(w, 403, "not_allowed")
		return
	}
	if err := s.DB.DeleteDraft(draftID); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleDraftsList 当前用户的进行中草稿（网页"我的"tab 的草稿确认卡）。
func (s *Server) handleDraftsList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	drafts, err := s.DB.ListDraftsForUser(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{"drafts": drafts})
}

// handleSharesList 我可见的分享（共享 tab 数据源；行带 @发布者用户名），并附加
// 当前用户设备上这些分享的安装状态（网页徽标，§9）。installs 键按分享行过滤：
// 不可见分享（含撤回后仍留在设备上的安装状态）不出现，不给它的名字空间泄漏
// 任何信息。
func (s *Server) handleSharesList(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	shares, err := s.DB.ListSharesForUser(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind != "" {
		filtered := shares[:0]
		for _, row := range shares {
			if row.Kind == kind {
				filtered = append(filtered, row)
			}
		}
		shares = filtered
	}
	installs, err := s.DB.ListInstallStatuses(user.ID)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	marked := make(map[string][]db.InstallStatusRow, len(shares))
	for _, row := range shares {
		if st := installs[row.ID]; len(st) > 0 {
			marked[row.ID] = st
		}
	}
	writeJSON(w, 200, map[string]any{"shares": shares, "installs": marked})
}

// handleShareDetail 分享详情：版本历史 + 当前版本定义预览。可见性先经
// GetShareRow（ShareCanSeeSQL）把关，版本历史只对可见者返回。
func (s *Server) handleShareDetail(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	kind := chi.URLParam(r, "kind")
	id := chi.URLParam(r, "id")
	if kind != share.KindSkill && kind != share.KindMCP {
		writeErr(w, 404, "not_found")
		return
	}
	row, err := s.DB.GetShareRow(user.ID, id)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	versions, definition, secrets, err := s.DB.ShareVersions(id)
	if err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, map[string]any{
		"share":      row,
		"versions":   versions,
		"definition": definition,
		"secrets":    secrets,
	})
}

// handleShareToggle 共享开关与可见性（发布者；admin 可对 team 分享）。
func (s *Server) handleShareToggle(w http.ResponseWriter, r *http.Request) {
	user := UserFrom(r)
	kind := chi.URLParam(r, "kind")
	id := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	var in struct {
		Shared     *bool   `json:"shared"`
		Visibility *string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, 400, "bad_request")
		return
	}
	row, err := s.DB.GetShareRow(user.ID, id)
	if err != nil {
		writeDBErr(w, err)
		return
	}
	if row.Kind != kind {
		writeErr(w, 404, "not_found")
		return
	}
	if err := s.DB.SetShareFlag(id, user.ID, user.Role == "admin", in.Shared, in.Visibility); err != nil {
		writeDBErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
