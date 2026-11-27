package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"

	"lumen/internal/db"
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

// handleDeviceJobs 取指令（GET /api/device/jobs，只认 Bearer）。设备与清单这个
// 里程碑里服务端还没有指令可发，响应的三个列表都是空的；取指令只是刷新设备的
// 最近在线时间。
func (s *Server) handleDeviceJobs(w http.ResponseWriter, r *http.Request) {
	dev, ok := s.registeredDevice(w, r)
	if !ok {
		return
	}
	if err := s.DB.TouchDevice(dev.ID); err != nil {
		writeErr(w, 500, "internal")
		return
	}
	writeJSON(w, 200, share.JobsResponse{
		Jobs:    []share.Job{},
		Revoked: []share.ShareRef{},
		Updates: []share.UpdateRef{},
	})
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
	Name        string             `json:"name"`
	ContentSHA  string             `json:"contentSha"`
	ValidName   bool               `json:"validName"` // 名字能否用于分享
	NameClash   bool               `json:"nameClash"` // 某台设备上另有同名而不同内容的条目
	Description string             `json:"description,omitempty"`
	Size        int64              `json:"size,omitempty"`
	FileCount   int                `json:"fileCount,omitempty"`
	Transport   string             `json:"transport,omitempty"`
	Command     string             `json:"command,omitempty"`
	Secrets     []string           `json:"secrets,omitempty"`
	HasLeftover bool               `json:"hasLeftover,omitempty"`
	Devices     []catalogDeviceRef `json:"devices"` // 同一份内容在哪几台设备上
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
	entries, err := s.DB.ListCatalogForUser(user.ID)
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
		key := e.Kind + "\x00" + e.ContentSHA + "\x00" + e.Name
		i, ok := index[key]
		if !ok {
			i = len(*list)
			index[key] = i
			*list = append(*list, catalogEntry{
				Name:       e.Name,
				ContentSHA: e.ContentSHA,
				ValidName:  share.ValidName(e.Name),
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
		entry.Devices = append(entry.Devices, catalogDeviceRef{DeviceID: e.DeviceID, ItemKey: e.ItemKey})
	}
	// 设备按"最近在线的在前"排：发布时默认取第一台。
	for _, list := range [][]catalogEntry{view.Skills, view.MCPs} {
		for i := range list {
			slices.SortFunc(list[i].Devices, func(a, b catalogDeviceRef) int {
				return order[a.DeviceID] - order[b.DeviceID]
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
