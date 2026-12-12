package db

import (
	"errors"
	"strings"
	"testing"
	"time"

	"lumen/internal/share"
)

// seedCatalog 造一台设备与最小清单（单条 skill 行），供发布链路测试用。
// devices.session_hash 故意无外键（迁移 0002 注释），测试可以用固定串。
func seedCatalog(t *testing.T, d *DB, owner, sessionHash, deviceName string, catalogOn bool, itemKey, itemName, contentSHA string) string {
	t.Helper()
	dev, err := d.UpsertDevice(owner, sessionHash, DeviceUpsert{
		Name: deviceName, Platform: "windows", Version: "t",
		Agents: []string{"claude", "codex"}, CatalogEnabled: catalogOn,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(dev.ID, []CatalogRow{{
		Kind: share.KindSkill, ItemKey: itemKey, Name: itemName,
		ContentSHA: contentSHA, Meta: `{"description":"d"}`,
	}}); err != nil {
		t.Fatal(err)
	}
	return dev.ID
}

// nowMs 是发布时间戳的固定值：发布链路断言只看版本号与可见性，不看绝对时间。
func nowMs() int64 { return 1795800000000 }

func TestPrepareJobAndDraft(t *testing.T) {
	d := openShareTestDB(t)
	owner := createShareUser(t, d, "alice")
	devID := seedCatalog(t, d, owner.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")

	jobID, draftID, err := d.CreatePrepareJob(owner.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if jobID == "" || draftID == "" {
		t.Fatalf("empty ids: %q %q", jobID, draftID)
	}
	job, err := d.GetJob(jobID)
	if err != nil || job.Kind != "prepare" || job.State != "pending" || job.DraftID != draftID {
		t.Fatalf("job = %+v, %v", job, err)
	}
	draft, err := d.GetDraft(draftID)
	if err != nil || draft.State != "pending" || draft.ItemKey != "k1" {
		t.Fatalf("draft = %+v, %v", draft, err)
	}

	// 幂等：同设备同条目再 prepare → 复用同一份 pending 草稿与指令
	jobID2, draftID2, err := d.CreatePrepareJob(owner.ID, devID, "", share.KindSkill, "k1")
	if err != nil || jobID2 != jobID || draftID2 != draftID {
		t.Fatalf("prepare not idempotent: %q/%q vs %q/%q (%v)", jobID2, draftID2, jobID, draftID, err)
	}
}

func TestPrepareRejectsForeignDeviceAndUnknownItem(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")

	// bob 对 alice 的设备建 prepare → 拒绝
	if _, _, err := d.CreatePrepareJob(bob.ID, devID, "", share.KindSkill, "k1"); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("foreign device must be rejected, got %v", err)
	}
	// 清单里不存在的条目 → 拒绝（ErrCatalogMismatch，可被 writeDBErr 判别）
	if _, _, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k-ghost"); !errors.Is(err, ErrCatalogMismatch) {
		t.Fatalf("unknown item must be rejected with ErrCatalogMismatch, got %v", err)
	}
}

func TestPublishFlow(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	_, draftID, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}

	// 设备把草稿置为 ready
	manifest := `{"name":"demo","files":[{"path":"SKILL.md","sha256":"abc","size":3,"executable":false}]}`
	if err := d.SetDraftReady(draftID, "sha-1", "arch-1", manifest, `[]`, 3, 1); err != nil {
		t.Fatal(err)
	}

	// 首次发布 → 版本 1
	if err := d.PublishDraft(draftID, "team", nowMs(), false); err != nil {
		t.Fatal(err)
	}
	shares, err := d.ListSharesForUser(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(shares) != 1 {
		t.Fatalf("shares = %d, want 1", len(shares))
	}
	s := shares[0]
	if s.Kind != "skill" || s.Name != "demo" || s.OwnerUsername != "alice" ||
		s.Visibility != "team" || !s.Shared || s.CurrentVersion != 1 || s.ContentSHA != "sha-1" {
		t.Fatalf("share = %+v", s)
	}

	// 草稿已消费：成功发布后草稿删除
	if _, err := d.GetDraft(draftID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("consumed draft must be gone, got %v", err)
	}

	// 内容没变再发布 → ErrContentUnchanged：重新 prepare，内容指纹不变
	_, draftSame, err := d.CreatePrepareJob(alice.ID, devID, s.ID, share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDraftReady(draftSame, "sha-1", "arch-1", manifest, `[]`, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.PublishDraft(draftSame, "team", nowMs(), false); !errors.Is(err, ErrContentUnchanged) {
		t.Fatalf("err = %v, want ErrContentUnchanged", err)
	}
	// 内容没变的草稿同样被消费：无可发布之物，留着只会卡住发布动作直到过期
	if _, err := d.GetDraft(draftSame); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unchanged draft must be consumed, got %v", err)
	}

	// 内容变化 → 版本 2
	_, draftID2, err := d.CreatePrepareJob(alice.ID, devID, s.ID, share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDraftReady(draftID2, "sha-2", "arch-2", manifest, `[]`, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.PublishDraft(draftID2, "team", nowMs(), false); err != nil {
		t.Fatal(err)
	}
	shares, err = d.ListSharesForUser(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 列表行带当前版本的内容指纹：网页靠它判断本机内容是不是已经发过
	if shares[0].CurrentVersion != 2 || shares[0].ContentSHA != "sha-2" {
		t.Fatalf("share = %+v, want version 2 with its content sha", shares[0])
	}
}

// 同名但内容不同的另一份，走「开启分享」（草稿不带 shareId）发出来：发布者
// 已经分享过这个名字，直接发会把它当成新版本、替换掉正在用的内容。要先确认
// （ErrNameInUse，草稿留着）；确认后作为那个分享的新版本发布。明确点「发布
// 新版本」的草稿带着 shareId，不需要再确认（TestPublishFlow）。
func TestPublishSameNameDifferentContentNeedsConfirm(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	manifest := `{"name":"demo","files":[{"path":"SKILL.md","sha256":"abc","size":3,"executable":false}]}`
	_, draftID, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDraftReady(draftID, "sha-1", "arch-1", manifest, `[]`, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.PublishDraft(draftID, "team", nowMs(), false); err != nil {
		t.Fatal(err)
	}

	// 设备上还有一份同名、内容不同的 demo，用户点的是「开启分享」
	if err := d.ReplaceCatalog(devID, []CatalogRow{
		{Kind: share.KindSkill, ItemKey: "k1", Name: "demo", ContentSHA: "sha-1", Meta: `{"description":"d"}`},
		{Kind: share.KindSkill, ItemKey: "k2", Name: "demo", ContentSHA: "sha-2", Meta: `{"description":"d"}`},
	}); err != nil {
		t.Fatal(err)
	}
	_, draft2, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k2")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDraftReady(draft2, "sha-2", "arch-2", manifest, `[]`, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.PublishDraft(draft2, "team", nowMs(), false); !errors.Is(err, ErrNameInUse) {
		t.Fatalf("err = %v, want ErrNameInUse", err)
	}
	// 没确认：分享还是 v1，草稿留着等确认
	shares, err := d.ListSharesForUser(alice.ID)
	if err != nil || len(shares) != 1 || shares[0].CurrentVersion != 1 {
		t.Fatalf("shares = %+v err=%v, want v1 untouched", shares, err)
	}
	if _, err := d.GetDraft(draft2); err != nil {
		t.Fatalf("待确认的草稿不该被消费：%v", err)
	}

	// 确认 → 同一个分享的新版本，不是另一个同名分享
	if err := d.PublishDraft(draft2, "team", nowMs(), true); err != nil {
		t.Fatal(err)
	}
	shares, err = d.ListSharesForUser(alice.ID)
	if err != nil || len(shares) != 1 || shares[0].CurrentVersion != 2 || shares[0].ContentSHA != "sha-2" {
		t.Fatalf("shares = %+v err=%v, want one share at v2", shares, err)
	}
}

// 进不了清单的条目（带着原因、没有内容指纹）不能发起发布：它没有可打包的内容。
func TestPrepareRejectsProblemItem(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	dev, err := d.UpsertDevice(alice.ID, "sess-a", DeviceUpsert{
		Name: "dev1", Platform: "windows", Version: "t",
		Agents: []string{"claude", "codex"}, CatalogEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(dev.ID, []CatalogRow{{
		Kind: share.KindSkill, ItemKey: "k-bad", Name: "with-link", ContentSHA: "",
		Meta: `{"problem":"sub：skill 目录里有链接，无法分享"}`,
	}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.CreatePrepareJob(alice.ID, dev.ID, "", share.KindSkill, "k-bad"); !errors.Is(err, ErrCatalogMismatch) {
		t.Fatalf("err = %v, want ErrCatalogMismatch", err)
	}
}

func TestListSharesVisibility(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	_, draftID, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDraftReady(draftID, "sha-1", "arch-1", `{"name":"demo","files":[]}`, `[]`, 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.PublishDraft(draftID, "team", nowMs(), false); err != nil {
		t.Fatal(err)
	}

	// bob（team 可见）看得到，行里带 @发布者用户名
	bobs, err := d.ListSharesForUser(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobs) != 1 || bobs[0].OwnerUsername != "alice" {
		t.Fatalf("bob sees %+v", bobs)
	}
	shareID := bobs[0].ID

	// admin 可下架 team 分享（§8）：非本人的 bob 以 admin 身份把开关关掉
	if err := d.SetShareFlag(shareID, bob.ID, true, ptrBool(false), nil); err != nil {
		t.Fatal(err)
	}
	bobs, err = d.ListSharesForUser(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobs) != 0 {
		t.Fatalf("bob sees %d shares after admin shared=0, want 0", len(bobs))
	}

	// admin 也能重新上架（恢复现场，让下面的 owner 流程照常走）
	if err := d.SetShareFlag(shareID, bob.ID, true, ptrBool(true), nil); err != nil {
		t.Fatal(err)
	}
	bobs, err = d.ListSharesForUser(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobs) != 1 {
		t.Fatalf("bob sees %d shares after admin shared=1, want 1", len(bobs))
	}

	// 开关关掉 → 只剩 alice 自己看得到
	if err := d.SetShareFlag(shareID, alice.ID, false, ptrBool(false), nil); err != nil {
		t.Fatal(err)
	}
	bobs, err = d.ListSharesForUser(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobs) != 0 {
		t.Fatalf("bob sees %d shares after shared=0, want 0", len(bobs))
	}
	alices, err := d.ListSharesForUser(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(alices) != 1 || alices[0].Shared {
		t.Fatalf("owner must still see own (off) share: %+v", alices)
	}

	// bob 试图开关 alice 的分享 → 拒绝
	if err := d.SetShareFlag(shareID, bob.ID, false, ptrBool(true), nil); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("non-owner toggle must be rejected, got %v", err)
	}

	// admin 对 team 分享只能开关，不能改别人的可见性（§6 的偏离只覆盖开关）→ 拒绝
	if err := d.SetShareFlag(shareID, bob.ID, true, nil, ptrString("private")); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("admin must not change someone else's visibility, got %v", err)
	}

	// ---- private 可见性分支（设计 §12 矩阵）：谓词无 admin 分支的铁律 ----
	// 把 bob 升为库里的真 admin（此前 SetShareFlag 只是显式传参假扮），
	// 钉住「非 owner 的 admin 也看不到 private」；carol 是普通成员对照。
	if err := d.SetUserRole(bob.ID, "admin"); err != nil {
		t.Fatal(err)
	}
	carol := createShareUser(t, d, "carol")
	devPriv := seedCatalog(t, d, alice.ID, "sess-p", "dev-p", true, "k-priv", "privitem", "sha-priv")
	_, draftPriv, err := d.CreatePrepareJob(alice.ID, devPriv, "", share.KindSkill, "k-priv")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDraftReady(draftPriv, "sha-priv", "arch-priv", `{"name":"privitem","files":[]}`, `[]`, 0, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.PublishDraft(draftPriv, "private", nowMs(), false); err != nil {
		t.Fatal(err)
	}

	// owner 自己看得到（owner_id 分支；alice 恰好也是本库首号 admin，可见靠的是 owner 身份）
	alices, err = d.ListSharesForUser(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	var priv *ShareRow
	for i := range alices {
		if alices[i].Visibility == "private" {
			priv = &alices[i]
		}
	}
	if priv == nil || !priv.Shared || priv.OwnerUsername != "alice" || priv.Name != "privitem" {
		t.Fatalf("owner must see own private share: %+v", alices)
	}

	// 非 owner 一律不可见：普通用户与 admin 同判（ShareCanSeeSQL 无 admin 分支）；
	// GetShareRow 返回 NotFound（404 语义，不泄露存在性）。
	for _, viewer := range []*User{carol, bob} {
		rows, err := d.ListSharesForUser(viewer.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			t.Fatalf("%s must not see private share, got %+v", viewer.Username, rows)
		}
		if _, err := d.GetShareRow(viewer.ID, priv.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s GetShareRow on private must be NotFound, got %v", viewer.Username, err)
		}
	}
	// owner 的 GetShareRow 正常返回
	if got, err := d.GetShareRow(alice.ID, priv.ID); err != nil || got.Visibility != "private" || !got.Shared {
		t.Fatalf("owner GetShareRow = %+v, %v", got, err)
	}
}

func TestJobResultAndExpiry(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")
	jobID, _, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}

	if err := d.SetJobResult(jobID, "ok", `{"status":"ok","detail":"claude,codex"}`); err != nil {
		t.Fatal(err)
	}
	job, err := d.GetJob(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != "done" {
		t.Fatalf("state = %s, want done", job.State)
	}
	if !strings.Contains(job.Result, "ok") {
		t.Fatalf("result = %q", job.Result)
	}

	// 过期清扫：pending 且 expires_at < now → expired。阈值取真实时间的 8 天后，
	// 必然晚于指令 7 天的 expires_at；固定时间戳会随真实日期漂移成 flakes。
	jobID2, _, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ExpireStale(time.Now().Add(8 * 24 * time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	job2, err := d.GetJob(jobID2)
	if err != nil {
		t.Fatal(err)
	}
	if job2.State != "expired" {
		t.Fatalf("state = %s, want expired", job2.State)
	}
}

func TestListCatalogMergedFiltersDisabled(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	// catalog 关闭的设备：清单行保留在库里，但归并视图不出现（F9）
	seedCatalog(t, d, alice.ID, "sess-off", "dev-off", false, "k-off", "offitem", "sha-off")
	seedCatalog(t, d, alice.ID, "sess-on", "dev-on", true, "k-on", "onitem", "sha-on")

	merged, err := d.ListCatalogMerged(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || merged[0].Name != "onitem" {
		t.Fatalf("merged = %+v; catalog_enabled=0 must be filtered (F9)", merged)
	}
}

// 归并排序确定性（G6）：同设备同名列的顺序必须含 item_key 决胜。
func TestListCatalogMergedStableOrder(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k-b", "same", "sha-b")
	if err := d.ReplaceCatalog(devID, []CatalogRow{
		{Kind: share.KindSkill, ItemKey: "k-b", Name: "same", ContentSHA: "sha-b", Meta: `{}`},
		{Kind: share.KindSkill, ItemKey: "k-a", Name: "same", ContentSHA: "sha-a", Meta: `{}`},
	}); err != nil {
		t.Fatal(err)
	}
	merged, err := d.ListCatalogMerged(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 2 || merged[0].ItemKey != "k-a" || merged[1].ItemKey != "k-b" {
		t.Fatalf("order not deterministic by item_key (G6): %+v", merged)
	}
}

// 草稿列表（GET /api/shares/drafts 的数据源）：owner 过滤、过期过滤、
// 新在前，字段映射齐全（shareId/definition/secrets/error）。
func TestListDraftsForUser(t *testing.T) {
	d := openShareTestDB(t)
	alice := createShareUser(t, d, "alice")
	bob := createShareUser(t, d, "bob")
	devID := seedCatalog(t, d, alice.ID, "sess-a", "dev1", true, "k1", "demo", "sha-1")

	// alice 两条（先旧后新：第二条应是列表第一条），bob 一条
	_, oldID, err := d.CreatePrepareJob(alice.ID, devID, "", share.KindSkill, "k1")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond) // created_at 是毫秒时间戳，保证排序可辨
	dev2 := seedCatalog(t, d, alice.ID, "sess-b", "dev2", true, "k2", "mcp-a", "sha-2")
	_, newID, err := d.CreatePrepareJob(alice.ID, dev2, "", share.KindSkill, "k2")
	if err != nil {
		t.Fatal(err)
	}
	bobDev, err := d.UpsertDevice(bob.ID, "sess-bob", DeviceUpsert{
		Name: "dev-bob", Platform: "windows", Version: "t",
		Agents: []string{"claude"}, CatalogEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReplaceCatalog(bobDev.ID, []CatalogRow{{
		Kind: share.KindSkill, ItemKey: "kb", Name: "bobitem",
		ContentSHA: "sha-b", Meta: `{}`,
	}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.CreatePrepareJob(bob.ID, bobDev.ID, "", share.KindSkill, "kb"); err != nil {
		t.Fatal(err)
	}

	// 状态流转：old → ready（带 definition/secrets），new → failed（带 error）
	if err := d.SetDraftReady(oldID, "sha-pkg", "", `{"a":1}`, `["TOKEN"]`, 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := d.SetDraftFailed(newID, "打包失败：文件消失"); err != nil {
		t.Fatal(err)
	}

	rows, err := d.ListDraftsForUser(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("alice drafts = %d rows (want 2): %+v", len(rows), rows)
	}
	first, second := rows[0], rows[1]
	if first.ID != newID || second.ID != oldID {
		t.Fatalf("order not newest-first: %s then %s", first.ID, second.ID)
	}
	if first.State != "failed" || first.Error != "打包失败：文件消失" {
		t.Fatalf("failed draft row = %+v", first)
	}
	if second.State != "ready" || second.Definition != `{"a":1}` || second.Secrets != `["TOKEN"]` {
		t.Fatalf("ready draft row = %+v", second)
	}
	if second.ShareID != "" || second.ContentSHA != "sha-pkg" {
		t.Fatalf("shareId/contentSha mapping wrong: %+v", second)
	}

	// 过期草稿不出现（GetDraft 同口径）
	if _, err := d.Exec(`UPDATE drafts SET expires_at = ? WHERE id = ?`,
		time.Now().UnixMilli()-1, oldID); err != nil {
		t.Fatal(err)
	}
	rows, err = d.ListDraftsForUser(alice.ID)
	if err != nil || len(rows) != 1 || rows[0].ID != newID {
		t.Fatalf("expired draft must be filtered: rows=%+v err=%v", rows, err)
	}

	// owner 过滤：bob 只看得到自己那条
	bobRows, err := d.ListDraftsForUser(bob.ID)
	if err != nil || len(bobRows) != 1 || bobRows[0].Name != "bobitem" {
		t.Fatalf("bob drafts = %+v err=%v; owner scoping broken", bobRows, err)
	}
}
