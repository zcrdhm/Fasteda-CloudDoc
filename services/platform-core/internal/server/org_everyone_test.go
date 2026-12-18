package server_test

import "testing"

// 「全体成员」授权：覆盖所有未停用账号；新建账号自动加入；停用后移出；可改角色；取消授权后撤销。
func TestEveryoneGrant(t *testing.T) {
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
	e1 := mkUser("e1@test.local")
	mkUser("e2@test.local")

	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "public-lib", "kind": "team"})
	wsID := ws["id"].(string)

	roles := func() map[string]string {
		_, d, _ := doJSON(t, "GET", base+"/api/v1/workspaces/"+wsID+"/members", adm, nil)
		out := map[string]string{}
		for _, it := range d["items"].([]any) {
			m := it.(map[string]any)
			out[m["email"].(string)] = m["role"].(string)
		}
		return out
	}
	grant := func(org, role string) int {
		code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants", adm, map[string]any{"org_id": org, "role": role, "include_children": true})
		return code
	}

	if grant("__everyone__", "viewer") != 200 {
		t.Fatal("grant everyone")
	}
	r := roles()
	if r["e1@test.local"] != "viewer" || r["e2@test.local"] != "viewer" {
		t.Fatalf("everyone grant must cover existing accounts: %v", r)
	}

	// 列表显示为「全体成员」
	_, gl, _ := doJSON(t, "GET", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants", adm, nil)
	items := gl["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["org_name"] != "全体成员" {
		t.Fatalf("grant list: %v", gl)
	}

	// 新建账号自动获得
	mkUser("e3@test.local")
	if roles()["e3@test.local"] != "viewer" {
		t.Fatalf("new account must join everyone space: %v", roles())
	}

	// 停用后移出
	e1ID := e1
	code, _, _ := doJSON(t, "PATCH", base+"/api/v1/admin/users/"+e1ID, adm, map[string]any{"disabled": true})
	if code != 200 {
		t.Fatalf("disable: %d", code)
	}
	if _, ok := roles()["e1@test.local"]; ok {
		t.Fatalf("disabled account must leave everyone space: %v", roles())
	}
	doJSON(t, "PATCH", base+"/api/v1/admin/users/"+e1ID, adm, map[string]any{"disabled": false})
	if roles()["e1@test.local"] != "viewer" {
		t.Fatalf("re-enabled account must rejoin: %v", roles())
	}

	// 改成可编辑
	if grant("__everyone__", "editor") != 200 || roles()["e2@test.local"] != "editor" {
		t.Fatalf("role change must apply to everyone: %v", roles())
	}

	// 手动设置优先于全体成员授权：给 e2 手动设为 viewer，之后重算也不变；取消手动设置后回到 editor
	e2ID := func() string {
		_, sr, _ := doJSON(t, "GET", base+"/api/v1/users/search?q=e2@test.local", adm, nil)
		return sr["items"].([]any)[0].(map[string]any)["id"].(string)
	}()
	doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members/batch", adm, map[string]any{"action": "set_role", "role": "viewer", "user_ids": []string{e2ID}})
	doJSON(t, "PATCH", base+"/api/v1/admin/users/"+e1ID, adm, map[string]any{"disabled": true})
	doJSON(t, "PATCH", base+"/api/v1/admin/users/"+e1ID, adm, map[string]any{"disabled": false}) // 触发重算
	if roles()["e2@test.local"] != "viewer" || roles()["e1@test.local"] != "editor" {
		t.Fatalf("manual setting must survive resync: %v", roles())
	}
	_, rv, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members/batch", adm, map[string]any{"action": "remove", "user_ids": []string{e2ID}})
	if rv["reverted"].(float64) != 1 || roles()["e2@test.local"] != "editor" {
		t.Fatalf("remove manual setting must restore everyone role: %v %v", rv, roles())
	}

	// 取消授权：全员失去（没有手动添加的人不受影响）
	if code, _, _ := doJSON(t, "DELETE", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants/__everyone__", adm, nil); code != 200 {
		t.Fatal("delete everyone grant")
	}
	if r := roles(); r["e1@test.local"] != "" || r["e2@test.local"] != "" || r["e3@test.local"] != "" {
		t.Fatalf("removing everyone grant must revoke: %v", r)
	}
}
