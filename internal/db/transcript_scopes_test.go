package db

import (
	"testing"
)

func TestDepartmentManagerVisibilityAndMultiDimScopes(t *testing.T) {
	d := newTestDB(t)
	admin, _ := d.CreateUser(CreateUserParams{Username: "admin"})
	mgr, _ := d.CreateUser(CreateUserParams{Username: "mgr"})
	subMember, _ := d.CreateUser(CreateUserParams{Username: "sub"})
	sibling, _ := d.CreateUser(CreateUserParams{Username: "sibling"})
	unassigned, _ := d.CreateUser(CreateUserParams{Username: "unassigned"})

	// 组织树：tech -> pay -> settle；tech -> infra
	tech, err := d.CreateDepartment(nil, "技术中心", 0)
	if err != nil {
		t.Fatal(err)
	}
	pay, err := d.CreateDepartment(&tech.ID, "支付部", 0)
	if err != nil {
		t.Fatal(err)
	}
	settle, err := d.CreateDepartment(&pay.ID, "结算组", 0)
	if err != nil {
		t.Fatal(err)
	}
	infra, err := d.CreateDepartment(&tech.ID, "基础架构部", 0)
	if err != nil {
		t.Fatal(err)
	}

	_ = d.SetUserDepartment(mgr.ID, &pay.ID)
	_ = d.SetUserDepartment(subMember.ID, &settle.ID)
	_ = d.SetUserDepartment(sibling.ID, &infra.ID)
	_ = d.SetDepartmentManagers(pay.ID, []string{mgr.ID})

	// 未绑定设备归属 settle（pay 的子部门）
	devSettle, _, err := d.EnrollDevice("dev-settle", "tok-settle", "", DeviceUpsert{
		Name: "SettlePC", Platform: "windows", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDeviceDepartment(devSettle.ID, &settle.ID); err != nil {
		t.Fatal(err)
	}

	sameCwd := `~\IdeaProjects\lumen`
	trMgr := d.mustCreateTranscriptInFolder(t, mgr.ID, &sameCwd, 2000)
	trSub := d.mustCreateTranscriptInFolder(t, subMember.ID, &sameCwd, 3000)
	trSibling := d.mustCreateTranscriptInFolder(t, sibling.ID, &sameCwd, 4000)
	trUnassigned := d.mustCreateTranscriptInFolder(t, unassigned.ID, &sameCwd, 5000)

	// 插入一条未绑定设备会话（位于 settle 部门）
	trDevID := "tr-dev-settle"
	if _, err := d.Exec(`INSERT INTO transcripts
		(id, user_id, device_id, transcript_id, source, sha256, cwd, created_at, updated_at)
		VALUES (?, NULL, ?, 'tid-dev-1', 'codex', 'sha-dev', ?, 3500, 3500)`,
		trDevID, devSettle.ID, sameCwd); err != nil {
		t.Fatal(err)
	}

	// 1. 部门负责人 mgr 可见自己、子部门成员 sub、以及子部门未绑定设备 devSettle，不可见兄弟部门与未分配
	if !d.CanSeeTranscript(mgr.ID, trMgr) || !d.CanSeeTranscript(mgr.ID, trSub) || !d.CanSeeTranscript(mgr.ID, trDevID) {
		t.Fatal("manager should see own, child-dept member, and child-dept unbound device transcripts")
	}
	if d.CanSeeTranscript(mgr.ID, trSibling) || d.CanSeeTranscript(mgr.ID, trUnassigned) {
		t.Fatal("manager must NOT see sibling dept or unassigned transcripts")
	}

	// 2. 全局查看时间下限同样约束部门负责人
	if err := d.SetSessionVisibilitySince(3200); err != nil {
		t.Fatal(err)
	}
	if d.CanSeeTranscript(mgr.ID, trSub) {
		t.Fatal("manager should respect visibility window for child dept transcript")
	}
	if !d.CanSeeTranscript(mgr.ID, trDevID) {
		t.Fatal("manager should still see child dept transcript after visibility window")
	}
	_ = d.SetSessionVisibilitySince(0)

	// 3. 管理员按部门过滤（含子部门）：department=pay 命中 trMgr + trSub + trDevID（共 3 条）
	payRows, err := d.ListVisibleTranscriptsScoped(admin.ID, nil, nil, TranscriptScopeFilter{DepartmentID: &pay.ID}, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(payRows) != 3 {
		t.Fatalf("admin dept=pay rows = %d, want 3", len(payRows))
	}

	// 4. 同名目录跨人精准隔离：ownerUser=sub 只看 sub 的 1 条，ownerDevice=devSettle 只看设备 1 条
	subFolders, err := d.ListVisibleFoldersScoped(admin.ID, TranscriptScopeFilter{OwnerUserID: &subMember.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(subFolders) != 1 || subFolders[0].Sessions != 1 {
		t.Fatalf("subFolders = %+v, want 1 session", subFolders)
	}
	devFolders, err := d.ListVisibleFoldersScoped(admin.ID, TranscriptScopeFilter{OwnerDeviceID: &devSettle.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(devFolders) != 1 || devFolders[0].Sessions != 1 {
		t.Fatalf("devFolders = %+v, want 1 session", devFolders)
	}

	// 5. 未分配部门过滤：department=__unassigned__ 只命中 trUnassigned
	unassignedKey := UnassignedDepartmentSentinel
	unRows, err := d.ListVisibleTranscriptsScoped(admin.ID, nil, nil, TranscriptScopeFilter{DepartmentID: &unassignedKey}, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(unRows) != 1 || unRows[0].ID != trUnassigned {
		t.Fatalf("unassigned rows = %+v, want only trUnassigned", unRows)
	}

	// 6. ListTranscriptScopes：校验管理员视角下的部门树汇总
	scopes, err := d.ListTranscriptScopes(admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if scopes.TotalSessions != 5 || scopes.UnassignedSessions != 1 || len(scopes.UnboundDevices) != 1 {
		t.Fatalf("admin scopes = %+v", scopes)
	}
	deptMap := map[string]ScopeDepartment{}
	for _, sd := range scopes.Departments {
		deptMap[sd.ID] = sd
	}
	if deptMap[tech.ID].Sessions != 4 || deptMap[pay.ID].Sessions != 3 || deptMap[settle.ID].Sessions != 2 {
		t.Fatalf("dept session rollup = tech:%d pay:%d settle:%d",
			deptMap[tech.ID].Sessions, deptMap[pay.ID].Sessions, deptMap[settle.ID].Sessions)
	}
}
