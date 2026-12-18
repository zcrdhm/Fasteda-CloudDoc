package server_test

import "testing"

func TestOrgUnitTreeLimits(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	create := func(name, parent string) (int, string) {
		code, o, _ := doJSON(t, "POST", base+"/api/v1/admin/org-units", adm, map[string]any{"name": name, "parent_id": parent})
		id, _ := o["id"].(string)
		return code, id
	}
	// 建 5 级
	var ids []string
	parent := ""
	for i := 1; i <= 5; i++ {
		code, id := create("L"+string(rune('0'+i)), parent)
		if code != 201 {
			t.Fatalf("level %d: %d", i, code)
		}
		ids = append(ids, id)
		parent = id
	}
	// 第 6 级被拒绝
	if code, _ := create("L6", parent); code != 400 {
		t.Fatalf("level 6 must be rejected, got %d", code)
	}
	// 同级重名
	if code, _ := create("l1", ""); code != 409 {
		t.Fatalf("dup sibling: %d", code)
	}
	if code, _ := create("a/b", ""); code != 400 {
		t.Fatalf("slash in name: %d", code)
	}
	// 含子部门的删除被拒
	if code, _, _ := doJSON(t, "DELETE", base+"/api/v1/admin/org-units/"+ids[0], adm, nil); code != 409 {
		t.Fatalf("delete with children: %d", code)
	}
	// 不能移到自己的子孙下
	patch := func(id string, body map[string]any) int {
		code, _, _ := doJSON(t, "PATCH", base+"/api/v1/admin/org-units/"+id, adm, body)
		return code
	}
	if code := patch(ids[0], map[string]any{"parent_id": ids[3]}); code != 400 {
		t.Fatalf("cycle: %d", code)
	}
	// 另建一个顶级 X，把 L2 子树（高度 4）移到 X 下 → 5 级，成功；再移到 X 的子部门下 → 6 级，失败
	_, x := create("X", "")
	_, y := create("Y", x)
	if code := patch(y, map[string]any{"name": "Y2"}); code != 200 {
		t.Fatalf("rename: %d", code)
	}
	if code := patch(ids[1], map[string]any{"parent_id": y}); code != 400 {
		t.Fatalf("move would make 6 levels: %d", code)
	}
	if code := patch(ids[1], map[string]any{"parent_id": x}); code != 200 {
		t.Fatalf("move to X: %d", code)
	}
	// 列表带层级与含子部门人数字段
	_, ol, _ := doJSON(t, "GET", base+"/api/v1/admin/org-units", adm, nil)
	levels := map[string]float64{}
	for _, it := range ol["items"].([]any) {
		m := it.(map[string]any)
		levels[m["name"].(string)] = m["level"].(float64)
	}
	if levels["L5"] != 5 || levels["L2"] != 2 || levels["X"] != 1 {
		t.Fatalf("levels: %v", levels)
	}
}

func TestDirectoryDepartmentPath(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, conn, _ := doJSON(t, "POST", base+"/api/v1/directory-connectors", adm, map[string]any{"type": "windows_ad", "host": "mock-ad.local"})
	cid := conn["id"].(string)
	if code, out, _ := doJSON(t, "POST", base+"/api/v1/directory-connectors/"+cid+"/import", adm, map[string]any{"csv": "p.user,P User,p.user@t.local,研发部/前端组/React组\np.two,P Two,p.two@t.local,研发部/前端组"}); code != 200 {
		t.Fatalf("import: %d %v", code, out)
	}
	_, ol, _ := doJSON(t, "GET", base+"/api/v1/admin/org-units", adm, nil)
	levels := map[string]float64{}
	for _, it := range ol["items"].([]any) {
		m := it.(map[string]any)
		levels[m["name"].(string)] = m["level"].(float64)
	}
	if levels["研发部"] != 1 || levels["前端组"] != 2 || levels["React组"] != 3 {
		t.Fatalf("path levels: %v", levels)
	}
	if len(levels) != 3 {
		t.Fatalf("duplicate departments created: %v", levels)
	}
}
