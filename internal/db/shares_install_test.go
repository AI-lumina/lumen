package db

import (
	"errors"
	"fmt"
	"testing"

	"lumen/internal/share"
)

// seedInstallDevice 造一台属于 owner 的设备（清单开关开），返回设备 id。
// 计划里的 seedDevice 在既有辅助里没有等价物，照 shares_publish_test.go 的
// seedCatalog 造设备部分封装。
func seedInstallDevice(t *testing.T, d *DB, ownerID string) string {
	t.Helper()
	dev, err := d.UpsertDevice(ownerID, createSession(t, d, ownerID), DeviceUpsert{
		Name: "dev-" + ownerID, Platform: "windows", Version: "t",
		Agents: []string{"claude", "codex"}, CatalogEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return dev.ID
}

// seedPublishedShare 照 TestPublishFlow 的路径（prepare → ready → publish）造一个
// 已发布 versions 个版本、shared 开关为 shared 的分享，返回 share id。每个版本用
// 不同的 content_sha，避免撞 ErrContentUnchanged；skill 的 definition 是合法
// manifest（PublishDraft 会解析求 size），MCP 的 definition 原样入库。
func seedPublishedShare(t *testing.T, d *DB, ownerID, kind, name string, versions int, shared bool) string {
	t.Helper()
	devID := seedInstallDevice(t, d, ownerID)
	itemKey := "k-" + name
	if err := d.ReplaceCatalog(devID, []CatalogRow{{
		Kind: kind, ItemKey: itemKey, Name: name,
		ContentSHA: "sha-" + name, Meta: `{"description":"d"}`,
	}}); err != nil {
		t.Fatal(err)
	}
	shareID := ""
	for v := 1; v <= versions; v++ {
		_, draftID, err := d.CreatePrepareJob(ownerID, devID, shareID, kind, itemKey)
		if err != nil {
			t.Fatal(err)
		}
		sha := fmt.Sprintf("sha-%s-v%d", name, v)
		archive, definition := "", fmt.Sprintf(`{"name":%q}`, name)
		if kind == share.KindSkill {
			archive = "arch-" + sha
			definition = fmt.Sprintf(
				`{"name":%q,"files":[{"path":"SKILL.md","sha256":%q,"size":3,"executable":false}]}`, name, sha)
		}
		if err := d.SetDraftReady(draftID, sha, archive, definition, `[]`, 3, 1); err != nil {
			t.Fatal(err)
		}
		if err := d.PublishDraft(draftID, "team", nowMs(), false); err != nil {
			t.Fatal(err)
		}
		if shareID == "" {
			if err := d.QueryRow(`SELECT id FROM shares WHERE owner_id = ? AND kind = ? AND name = ?`,
				ownerID, kind, name).Scan(&shareID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !shared {
		if err := d.SetShareFlag(shareID, ownerID, false, ptrBool(false), nil); err != nil {
			t.Fatal(err)
		}
	}
	return shareID
}

// 可见性矩阵（§6 指令创建约束）：可见才可装、幂等复用、别人的设备不泄露存在性。
func TestCreateInstallJobVisibility(t *testing.T) {
	d := openShareTestDB(t)
	alice, bob := createShareUser(t, d, "alice"), createShareUser(t, d, "bob")
	dev := seedInstallDevice(t, d, bob.ID)
	// alice 发布一条 team 分享
	shareID := seedPublishedShare(t, d, alice.ID, "skill", "demo-skill", 1, true)

	// bob 可见 → 建指令成功，版本=1
	id, ver, err := d.CreateInstallJob(bob.ID, dev, shareID, "skill")
	if err != nil || ver != 1 {
		t.Fatalf("id=%s ver=%d err=%v", id, ver, err)
	}
	// 幂等：再来一次拿到同一条 pending
	id2, _, err := d.CreateInstallJob(bob.ID, dev, shareID, "skill")
	if err != nil || id2 != id {
		t.Fatalf("idempotent: %s vs %s err=%v", id2, id, err)
	}
	// alice 把开关关掉（shared=0）→ bob 视角不可见 → 404
	if err := d.SetShareFlag(shareID, alice.ID, false, ptrBool(false), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.CreateInstallJob(bob.ID, dev, shareID, "skill"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	// 给别人的设备建指令 → 404
	if _, _, err := d.CreateInstallJob(alice.ID, dev, shareID, "skill"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

// 卸载不要求可见（§6：撤回之后也要能卸载），但分享行必须存在。
func TestCreateUninstallJobIgnoresVisibility(t *testing.T) {
	d := openShareTestDB(t)
	alice, bob := createShareUser(t, d, "alice"), createShareUser(t, d, "bob")
	dev := seedInstallDevice(t, d, bob.ID)
	shareID := seedPublishedShare(t, d, alice.ID, "mcp", "demo-mcp", 1, true)
	// bob 先装过（有上报）
	if err := d.ReplaceDeviceInstalls(dev, []share.InstallReport{
		{ShareID: shareID, Version: 1, State: "ok", Agents: []string{"claude"}},
	}); err != nil {
		t.Fatal(err)
	}
	// alice 下架：bob 不可见
	if err := d.SetShareFlag(shareID, alice.ID, false, ptrBool(false), nil); err != nil {
		t.Fatal(err)
	}
	// uninstall 不要求可见 → 仍能建
	id, err := d.CreateUninstallJob(bob.ID, dev, shareID, "mcp")
	if err != nil {
		t.Fatal(err)
	}
	// JobRow 没有 Reason 字段（S2 只取指令状态），reason 直接查库核对
	var reason string
	if err := d.QueryRow(`SELECT reason FROM jobs WHERE id = ?`, id).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	job, err := d.GetJob(id)
	if err != nil || job.Kind != "uninstall" || job.State != "pending" || reason != "user" {
		t.Fatalf("job = %+v reason=%q err=%v", job, reason, err)
	}
	// 分享行不存在 → 404
	if _, err := d.CreateUninstallJob(bob.ID, dev, "no-such-share", "mcp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

// 上报替换（E10）：未知 share_id 的行静默丢弃；全量替换语义。
func TestReplaceDeviceInstallsFiltersUnknownShares(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	dev := seedInstallDevice(t, d, alice.ID)
	shareID := seedPublishedShare(t, d, alice.ID, "skill", "kept", 1, true)
	err := d.ReplaceDeviceInstalls(dev, []share.InstallReport{
		{ShareID: shareID, Version: 1, State: "ok", Agents: []string{"claude", "codex"}},
		{ShareID: "ghost", Version: 1, State: "ok", Agents: []string{"claude"}}, // 未知 → 丢弃
	})
	if err != nil {
		t.Fatal(err)
	}
	statuses, err := d.ListInstallStatuses(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses[shareID]) != 1 || len(statuses["ghost"]) != 0 {
		t.Fatalf("statuses = %+v", statuses)
	}
	if st := statuses[shareID][0]; st.DeviceName == "" || st.State != "ok" {
		t.Fatalf("row = %+v", st)
	}
	// 全量替换语义：第二次上报把它清掉
	if err := d.ReplaceDeviceInstalls(dev, nil); err != nil {
		t.Fatal(err)
	}
	statuses, _ = d.ListInstallStatuses(alice.ID)
	if len(statuses[shareID]) != 0 {
		t.Fatalf("not replaced: %+v", statuses)
	}
}

// revoked 派生（§7.5）：已装、但已对其所有者不可见的分享。判定只经
// ShareCanSeeSQL 取反，不出现第二份可见性条件。
func TestListRevokedForDevice(t *testing.T) {
	d := openShareTestDB(t)
	alice, bob := createShareUser(t, d, "alice"), createShareUser(t, d, "bob")
	dev := seedInstallDevice(t, d, bob.ID)
	on := seedPublishedShare(t, d, alice.ID, "skill", "on", 1, true)
	off := seedPublishedShare(t, d, alice.ID, "skill", "off", 1, true)
	if err := d.SetShareFlag(off, alice.ID, false, ptrBool(false), nil); err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceDeviceInstalls(dev, []share.InstallReport{
		{ShareID: on, Version: 1, State: "ok", Agents: []string{"claude"}},
		{ShareID: off, Version: 1, State: "ok", Agents: []string{"claude"}},
	}); err != nil {
		t.Fatal(err)
	}
	revoked, err := d.ListRevokedForDevice(dev, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0] != off {
		t.Fatalf("revoked = %v", revoked)
	}
}

// 版本详情读取：skill 带 archive_sha 与 manifest size，MCP 的 archive_sha
// 归一为空串；不存在的版本 ErrNotFound。
func TestGetShareVersionDetail(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	skill := seedPublishedShare(t, d, alice.ID, "skill", "det-skill", 2, true)
	v, err := d.GetShareVersionDetail(skill, 2)
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != "skill" || v.Name != "det-skill" || v.Version != 2 ||
		v.ContentSHA != "sha-det-skill-v2" || v.ArchiveSHA != "arch-sha-det-skill-v2" ||
		v.Secrets != `[]` || v.Size != 3 || v.Definition == "" {
		t.Fatalf("detail = %+v", v)
	}
	// 旧版本仍可读
	if old, err := d.GetShareVersionDetail(skill, 1); err != nil || old.Version != 1 {
		t.Fatalf("v1 = %+v, %v", old, err)
	}
	// MCP：archive_sha 为 NULL → 空串，size 0
	mcp := seedPublishedShare(t, d, alice.ID, "mcp", "det-mcp", 1, true)
	m, err := d.GetShareVersionDetail(mcp, 1)
	if err != nil {
		t.Fatal(err)
	}
	if m.Kind != "mcp" || m.ArchiveSHA != "" || m.Size != 0 {
		t.Fatalf("mcp detail = %+v", m)
	}
	// 不存在的版本 → ErrNotFound
	if _, err := d.GetShareVersionDetail(skill, 9); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

// install 与 uninstall 的 pending 互不复用：同设备同分享各有一条 pending 指令。
// 复用查询若丢了 kind 条件，uninstall 会错误地复用 install 的指令——钉住它。
func TestInstallAndUninstallJobsIndependent(t *testing.T) {
	d := openShareTestDB(t)
	bob := createShareUser(t, d, "bob")
	alice := createShareUser(t, d, "alice")
	dev := seedInstallDevice(t, d, bob.ID)
	shareID := seedPublishedShare(t, d, alice.ID, "skill", "xk", 1, true)

	instID, _, err := d.CreateInstallJob(bob.ID, dev, shareID, "skill")
	if err != nil {
		t.Fatal(err)
	}
	unID, err := d.CreateUninstallJob(bob.ID, dev, shareID, "skill")
	if err != nil {
		t.Fatal(err)
	}
	if instID == unID {
		t.Fatal("uninstall reused the pending install job")
	}
	// 各自再建：分别复用自己 kind 的 pending
	inst2, _, err := d.CreateInstallJob(bob.ID, dev, shareID, "skill")
	if err != nil || inst2 != instID {
		t.Fatalf("install reuse: %s vs %s err=%v", inst2, instID, err)
	}
	un2, err := d.CreateUninstallJob(bob.ID, dev, shareID, "skill")
	if err != nil || un2 != unID {
		t.Fatalf("uninstall reuse: %s vs %s err=%v", un2, unID, err)
	}
}

// install 指令经 ListPendingJobs 带出 ShareKind（S3 的 TargetKind 返工点）：
// 客户端按它分流安装路径；prepare 指令的 ShareKind 语义由 DraftKind 承担，
// 新分享（share_id 空串）JOIN 不中应为空。
func TestListPendingJobsShareKind(t *testing.T) {
	d := openShareTestDB(t)
	bob := createShareUser(t, d, "bob")
	alice := createShareUser(t, d, "alice")
	dev := seedInstallDevice(t, d, bob.ID)
	skill := seedPublishedShare(t, d, alice.ID, "skill", "sk-share", 1, true)
	if _, _, err := d.CreateInstallJob(bob.ID, dev, skill, "skill"); err != nil {
		t.Fatal(err)
	}
	rows, err := d.ListPendingJobs(dev)
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	if rows[0].Kind != "install" || rows[0].ShareKind != "skill" {
		t.Fatalf("row = %+v", rows[0])
	}
	// 冒烟抓到的缺失通道：install 指令必须带目标版本（wire Version）
	if rows[0].Version != 1 {
		t.Fatalf("version = %d, want 1（row=%+v）", rows[0].Version, rows[0])
	}
}

// URL 的 kind 段与分享实际 kind 不一致 → ErrNotFound（404，不泄露存在性）。
func TestInstallJobKindMismatch(t *testing.T) {
	d := openShareTestDB(t)
	bob := createShareUser(t, d, "bob")
	alice := createShareUser(t, d, "alice")
	dev := seedInstallDevice(t, d, bob.ID)
	shareID := seedPublishedShare(t, d, alice.ID, "skill", "kmm", 1, true)
	if _, _, err := d.CreateInstallJob(bob.ID, dev, shareID, "mcp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched kind install err = %v", err)
	}
	if _, err := d.CreateUninstallJob(bob.ID, dev, shareID, "mcp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mismatched kind uninstall err = %v", err)
	}
	// 一致的 kind 正常
	if _, _, err := d.CreateInstallJob(bob.ID, dev, shareID, "skill"); err != nil {
		t.Fatal(err)
	}
}
