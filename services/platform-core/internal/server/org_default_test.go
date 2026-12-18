package server_test

import "testing"

// 优先级：手动设置 > 部门 / 全体成员授权 > 新成员默认角色（兜底）。
// 改默认角色时，靠默认角色进入的成员跟着变；手动设置和授权不受影响。
func TestDefaultRoleFallback(t *testing.T) {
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
	mkOrg := func(name string) string {
		_, o, _ := doJSON(t, "POST", base+"/api/v1/admin/org-units", adm, map[string]any{"name": name, "parent_id": ""})
		return o["id"].(string)
	}
	orgA := mkOrg("财务部")
	f1 := mkUser("f1@test.local")
	mkUser("f2@test.local")
	if code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/users/"+f1+"/orgs", adm, map[string]any{"org_unit_ids": []string{orgA}}); code != 200 {
		t.Fatal("set org")
	}

	// 公共库，默认角色 editor；创建后再加入的用户自动获得默认角色
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "fin-lib", "kind": "company", "default_member_role": "editor"})
	wsID := ws["id"].(string)
	roles := func(ws string) map[string]string {
		_, d, _ := doJSON(t, "GET", base+"/api/v1/workspaces/"+ws+"/members", adm, nil)
		out := map[string]string{}
		for _, it := range d["items"].([]any) {
			m := it.(map[string]any)
			out[m["email"].(string)] = m["role"].(string)
		}
		return out
	}
	batch := func(ws string, body map[string]any) map[string]any {
		_, out, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+ws+"/members/batch", adm, body)
		return out
	}
	grant := func(ws, org, role string) {
		if code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+ws+"/org-grants", adm, map[string]any{"org_id": org, "role": role, "include_children": true}); code != 200 {
			t.Fatalf("grant %s %s: %d", org, role, code)
		}
	}
	setDefault := func(ws, role string) {
		if code, _, _ := doJSON(t, "PATCH", base+"/api/v1/workspaces/"+ws, adm, map[string]any{"default_member_role": role}); code != 200 {
			t.Fatalf("set default %s: %d", role, code)
		}
	}

	// 1. 部门 viewer 与默认 editor 并存：部门优先（兜底只给没有授权的人）
	grant(wsID, orgA, "viewer")
	if r := roles(wsID); r["f1@test.local"] != "viewer" || r["f2@test.local"] != "editor" {
		t.Fatalf("dept beats default, default is fallback: %v", r)
	}

	// 2. 改默认角色为 viewer：靠默认进入的 f2 跟着变，f1 仍是部门的 viewer
	setDefault(wsID, "viewer")
	if r := roles(wsID); r["f2@test.local"] != "viewer" || r["f1@test.local"] != "viewer" {
		t.Fatalf("default change must propagate to default-only members: %v", r)
	}

	// 3. 默认改为 admin 也不会压过部门 viewer（兜底不是下限）
	setDefault(wsID, "admin")
	if r := roles(wsID); r["f2@test.local"] != "admin" || r["f1@test.local"] != "viewer" {
		t.Fatalf("default is not a floor: %v", r)
	}

	// 4. 手动设置 f2 为 editor → 改默认角色不影响他
	batch(wsID, map[string]any{"action": "set_role", "role": "editor", "user_ids": []string{userIDByEmail(t, base, adm, "f2@test.local")}})
	setDefault(wsID, "viewer")
	if r := roles(wsID); r["f2@test.local"] != "editor" {
		t.Fatalf("manual setting must beat default: %v", r)
	}

	// 5. 取消手动设置 → 恢复为当前默认角色 viewer，并计入 reverted
	out := batch(wsID, map[string]any{"action": "remove", "user_ids": []string{userIDByEmail(t, base, adm, "f2@test.local")}})
	if out["reverted"].(float64) != 1 || roles(wsID)["f2@test.local"] != "viewer" {
		t.Fatalf("removing manual must restore default: %v %v", out, roles(wsID))
	}

	// 6. 只靠默认角色的成员可以直接移除
	out = batch(wsID, map[string]any{"action": "remove", "user_ids": []string{userIDByEmail(t, base, adm, "f2@test.local")}})
	if len(out["skipped"].([]any)) != 0 {
		t.Fatalf("default-only member must be removable: %v", out)
	}
	if _, ok := roles(wsID)["f2@test.local"]; ok {
		t.Fatal("f2 should be removed")
	}

	// 7. 团队空间「加入全部用户」：默认 viewer；之后部门授权 editor 应抬高（不再被误判成手动设置）
	_, team, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "team-enroll", "kind": "team", "enroll_all_users": true, "default_member_role": "viewer"})
	teamID := team["id"].(string)
	if roles(teamID)["f1@test.local"] != "viewer" {
		t.Fatalf("team enroll-all default: %v", roles(teamID))
	}
	grant(teamID, orgA, "editor")
	if roles(teamID)["f1@test.local"] != "editor" {
		t.Fatalf("dept grant must lift enroll-all default member: %v", roles(teamID))
	}

	// 8. 只靠部门授权的成员不能在成员列表里直接移除
	out = batch(teamID, map[string]any{"action": "remove", "user_ids": []string{userIDByEmail(t, base, adm, "f1@test.local")}})
	if len(out["skipped"].([]any)) != 1 || roles(teamID)["f1@test.local"] != "editor" {
		t.Fatalf("dept-only member must not be removed directly: %v", out)
	}
}

func userIDByEmail(t *testing.T, base, tok, email string) string {
	t.Helper()
	_, sr, _ := doJSON(t, "GET", base+"/api/v1/users/search?q="+email, tok, nil)
	return sr["items"].([]any)[0].(map[string]any)["id"].(string)
}
