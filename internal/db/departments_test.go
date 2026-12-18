package db

import (
	"errors"
	"testing"
)

func TestDepartmentsTreeCycleMigrationAndManagers(t *testing.T) {
	d := newTestDB(t)
	admin, err := d.CreateUser(CreateUserParams{Username: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	alice, err := d.CreateUser(CreateUserParams{Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	bob, err := d.CreateUser(CreateUserParams{Username: "bob"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 多级创建与同级重名校验
	tech, err := d.CreateDepartment(nil, "技术中心", 1)
	if err != nil {
		t.Fatalf("create root: %v", err)
	}
	if _, err := d.CreateDepartment(nil, "技术中心", 0); !errors.Is(err, ErrDeptNameExists) {
		t.Fatalf("duplicate root want ErrDeptNameExists, got %v", err)
	}
	pay, err := d.CreateDepartment(&tech.ID, "支付部", 1)
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	settle, err := d.CreateDepartment(&pay.ID, "结算组", 1)
	if err != nil {
		t.Fatalf("create grandchild: %v", err)
	}

	// 2. 路径批量幂等建树
	created, nodes, err := d.BatchCreateDepartmentPaths([]string{
		"技术中心/支付部/结算组", // 全部已存在
		"技术中心/支付部/风控组", // 新建 1
		"产品中心/增长部",     // 新建 2
	})
	if err != nil {
		t.Fatalf("batch create: %v", err)
	}
	if created != 3 {
		t.Fatalf("created = %d, want 3", created)
	}
	if len(nodes) != 6 {
		t.Fatalf("nodes len = %d, want 6", len(nodes))
	}

	// 3. 移动防环检测
	if _, err := d.UpdateDepartment(tech.ID, nil, &settle.ID, true, nil); !errors.Is(err, ErrDeptCycle) {
		t.Fatalf("move parent under grandchild want ErrDeptCycle, got %v", err)
	}
	if _, err := d.UpdateDepartment(pay.ID, nil, &pay.ID, true, nil); !errors.Is(err, ErrDeptCycle) {
		t.Fatalf("move under self want ErrDeptCycle, got %v", err)
	}

	// 4. 成员、未绑定设备归属与汇总计数
	if err := d.SetUserDepartment(alice.ID, &settle.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := d.BatchSetUsersDepartment([]string{bob.ID, admin.ID}, &pay.ID); err != nil || n != 2 {
		t.Fatalf("batch set users = %d, %v", n, err)
	}
	dev, _, err := d.EnrollDevice("dept-dev-key", "dept-dev-tok", "", DeviceUpsert{
		Name: "BuildPC", Platform: "windows", Version: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDeviceDepartment(dev.ID, &settle.ID); err != nil {
		t.Fatal(err)
	}

	// 5. 部门负责人与递归管辖子树
	if err := d.SetDepartmentManagers(pay.ID, []string{bob.ID}); err != nil {
		t.Fatal(err)
	}
	managed, err := d.ManagedDepartmentIDs(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	// pay + settle + 风控组 = 3
	if len(managed) != 3 {
		t.Fatalf("managed len = %d, want 3: %v", len(managed), managed)
	}

	// 6. 校验树汇总：tech.TotalUsers = 3 (bob+admin in pay, alice in settle), TotalUnboundDevices = 1
	tree, err := d.ListDepartments()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]DepartmentNode{}
	for _, n := range tree {
		byID[n.ID] = n
	}
	if byID[tech.ID].TotalUsers != 3 || byID[tech.ID].TotalUnboundDevices != 1 {
		t.Fatalf("tech totals = %+v", byID[tech.ID])
	}
	if byID[settle.ID].Path != "技术中心 / 支付部 / 结算组" || byID[settle.ID].Depth != 2 {
		t.Fatalf("settle path/depth = %+v", byID[settle.ID])
	}
	if len(byID[pay.ID].Managers) != 1 || byID[pay.ID].Managers[0].Username != "bob" {
		t.Fatalf("pay managers = %+v", byID[pay.ID].Managers)
	}

	// 7. 删除有子部门节点应拒绝；删除叶子并迁移成员与设备到 pay
	if err := d.DeleteDepartment(pay.ID, nil); !errors.Is(err, ErrDeptHasChildren) {
		t.Fatalf("delete parent want ErrDeptHasChildren, got %v", err)
	}
	if err := d.DeleteDepartment(settle.ID, &pay.ID); err != nil {
		t.Fatalf("delete leaf with reassign: %v", err)
	}
	treeAfter, err := d.ListDepartments()
	if err != nil {
		t.Fatal(err)
	}
	byIDAfter := map[string]DepartmentNode{}
	for _, n := range treeAfter {
		byIDAfter[n.ID] = n
	}
	if byIDAfter[pay.ID].DirectUsers != 3 || byIDAfter[pay.ID].DirectUnboundDevices != 1 {
		t.Fatalf("pay direct after reassign = %+v", byIDAfter[pay.ID])
	}
}
