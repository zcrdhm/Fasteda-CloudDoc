package server_test

import "testing"

func TestDepartmentGrants(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)

	mkUser := func(email string) string {
		code, out, _ := doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{"email": email, "display_name": email, "password": "UserPass123!"})
		if code >= 300 {
			t.Fatalf("create user: %d %v", code, out)
		}
		_, sr, _ := doJSON(t, "GET", base+"/api/v1/users/search?q="+email, adm, nil)
		return sr["items"].([]any)[0].(map[string]any)["id"].(string)
	}
	u1, u2, u3 := mkUser("d1@test.local"), mkUser("d2@test.local"), mkUser("d3@test.local")
	mkOrg := func(name, parent string) string {
		_, o, _ := doJSON(t, "POST", base+"/api/v1/admin/org-units", adm, map[string]any{"name": name, "parent_id": parent})
		return o["id"].(string)
	}
	rd := mkOrg("研发部", "")
	rdSub := mkOrg("前端组", rd)
	ops := mkOrg("运维部", "")
	setOrg := func(uid string, orgs ...string) {
		if code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/users/"+uid+"/orgs", adm, map[string]any{"org_unit_ids": orgs}); code != 200 {
			t.Fatalf("set org: %d", code)
		}
	}
	setOrg(u1, rd)
	setOrg(u2, rdSub) // 子部门
	setOrg(u3, ops)

	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "dept-space", "kind": "team"})
	wsID, root := ws["id"].(string), ws["root_id"].(string)
	file := uploadFile(t, base, adm, root, "a.txt", []byte("hello dept"))

	roles := func() map[string]string {
		_, d, _ := doJSON(t, "GET", base+"/api/v1/workspaces/"+wsID+"/members", adm, nil)
		out := map[string]string{}
		for _, it := range d["items"].([]any) {
			m := it.(map[string]any)
			out[m["email"].(string)] = m["role"].(string)
		}
		return out
	}
	login := func(email string) string {
		_, l, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": email, "password": "UserPass123!"})
		return l["token"].(string)
	}
	canView := func(tok string) bool {
		code, _, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+file+"/preview", tok, nil)
		return code == 200
	}
	t1, t2, t3 := login("d1@test.local"), login("d2@test.local"), login("d3@test.local")
	if canView(t1) || canView(t2) || canView(t3) {
		t.Fatal("no access before any grant")
	}

	grant := func(org, role string, children bool) int {
		code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants", adm, map[string]any{"org_id": org, "role": role, "include_children": children})
		return code
	}
	// 授权研发部（含子部门）viewer：d1、d2 自动获得
	if grant(rd, "viewer", true) != 200 {
		t.Fatal("grant")
	}
	r := roles()
	if r["d1@test.local"] != "viewer" || r["d2@test.local"] != "viewer" || r["d3@test.local"] != "" {
		t.Fatalf("after grant: %v", r)
	}
	if !canView(t1) || !canView(t2) || canView(t3) {
		t.Fatal("department members must see the space, others must not")
	}
	// 不含子部门：d2 失去
	if grant(rd, "viewer", false) != 200 || roles()["d2@test.local"] != "" {
		t.Fatalf("include_children=false must drop sub-department: %v", roles())
	}
	grant(rd, "viewer", true)
	// 加入部门自动获得；离开部门自动失去
	setOrg(u3, ops, rd)
	if roles()["d3@test.local"] != "viewer" || !canView(t3) {
		t.Fatal("joining the department must grant access")
	}
	setOrg(u3, ops)
	if _, ok := roles()["d3@test.local"]; ok || canView(t3) {
		t.Fatal("leaving the department must revoke access")
	}
	// 多部门取最高；手动授权 + 部门授权取高；去掉手动后回落到部门
	grant(ops, "editor", true)
	setOrg(u1, rd, ops)
	if roles()["d1@test.local"] != "editor" {
		t.Fatalf("highest role wins: %v", roles())
	}
	setOrg(u1, rd)
	if roles()["d1@test.local"] != "viewer" {
		t.Fatalf("falls back after leaving ops: %v", roles())
	}
	batch := func(body map[string]any) map[string]any {
		_, out, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members/batch", adm, body)
		return out
	}
	// 手动提升 → editor；再手动移除 → 回到部门授予的 viewer，并提示
	if out := batch(map[string]any{"action": "set_role", "role": "editor", "user_ids": []string{u1}}); out["done"].(float64) != 1 || roles()["d1@test.local"] != "editor" {
		t.Fatalf("manual promote: %v %v", out, roles())
	}
	out := batch(map[string]any{"action": "remove", "user_ids": []string{u1}})
	if len(out["skipped"].([]any)) != 0 || out["reverted"].(float64) != 1 || roles()["d1@test.local"] != "viewer" {
		t.Fatalf("removing the manual setting restores the dept role: %v %v", out, roles())
	}
	// 只靠部门获得权限的成员没有手动设置可取消：提示并保持不变
	out = batch(map[string]any{"action": "remove", "user_ids": []string{u2}})
	if len(out["skipped"].([]any)) != 1 || roles()["d2@test.local"] != "viewer" {
		t.Fatalf("dept-only member has no manual setting to remove: %v %v", out, roles())
	}
	// 手动设置优先于部门授权：部门是 editor，手动改成 viewer → viewer（压低）
	grant(rd, "editor", true)
	out = batch(map[string]any{"action": "set_role", "role": "viewer", "user_ids": []string{u1}})
	if roles()["d1@test.local"] != "viewer" || len(out["skipped"].([]any)) != 0 {
		t.Fatalf("manual setting must lower the dept role: %v %v", out, roles())
	}
	// 部门授权再调高，手动设置仍然优先
	grant(rd, "admin", true)
	if roles()["d1@test.local"] != "viewer" {
		t.Fatalf("manual setting must survive a higher dept grant: %v", roles())
	}
	// 取消手动设置：恢复为部门授权角色
	out = batch(map[string]any{"action": "remove", "user_ids": []string{u1}})
	if out["reverted"].(float64) != 1 || roles()["d1@test.local"] != "admin" {
		t.Fatalf("removing manual setting must restore the dept role: %v %v", out, roles())
	}
	// 再手动设置一次，供后面的步骤使用
	grant(rd, "editor", true)
	batch(map[string]any{"action": "set_role", "role": "viewer", "user_ids": []string{u1}})
	if roles()["d1@test.local"] != "viewer" {
		t.Fatalf("manual viewer: %v", roles())
	}
	// 列表带来源信息
	_, md, _ := doJSON(t, "GET", base+"/api/v1/workspaces/"+wsID+"/members", adm, nil)
	foundVia := false
	for _, it := range md["items"].([]any) {
		m := it.(map[string]any)
		if m["email"] == "d2@test.local" && len(m["departments"].([]any)) > 0 {
			foundVia = true
		}
	}
	if !foundVia {
		t.Fatalf("members list must show departments: %v", md)
	}
	// 列出授权
	_, gl, _ := doJSON(t, "GET", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants", adm, nil)
	if len(gl["items"].([]any)) != 2 {
		t.Fatalf("grants: %v", gl)
	}
	// 删除授权：仅靠部门的成员全部失去；删除部门同理
	if code, _, _ := doJSON(t, "DELETE", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants/"+rd, adm, nil); code != 200 {
		t.Fatal("delete grant")
	}
	r = roles()
	if r["d2@test.local"] != "" || canView(t2) {
		t.Fatalf("d2 only had access through the department: %v", r)
	}
	if r["d1@test.local"] != "viewer" { // 之前手动设为 viewer 的角色在部门授权撤销后保留
		t.Fatalf("manually granted role must survive: %v", r)
	}
	// 校验：个人空间/未知部门/非法角色/非管理员
	if grant("nope", "viewer", true) != 404 || grant(rd, "owner", true) != 400 {
		t.Fatal("validation")
	}
	if code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants", t1, map[string]any{"org_id": rd, "role": "viewer"}); code != 403 {
		t.Fatalf("non-admin: %d", code)
	}
	// 删除部门会清理授权并撤销权限
	grant(ops, "editor", true)
	setOrg(u3, ops)
	if roles()["d3@test.local"] != "editor" {
		t.Fatal("ops member access")
	}
	doJSON(t, "DELETE", base+"/api/v1/admin/org-units/"+ops, adm, nil)
	if _, ok := roles()["d3@test.local"]; ok {
		t.Fatal("deleting the department must revoke its members' access")
	}
}
