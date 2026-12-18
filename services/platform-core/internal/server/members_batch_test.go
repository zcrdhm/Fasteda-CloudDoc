package server_test

import "testing"

func TestBatchMemberRoleAndRemove(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	_, lg, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	base := srv.URL

	for _, e := range []string{"liu.a@test.local", "liu.b@test.local", "wang@test.local", "x.liu@test.local"} {
		if code, _, _ := doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{"email": e, "display_name": e, "password": "UserPass123!"}); code >= 300 {
			t.Fatalf("create %s: %d", e, code)
		}
	}
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "mb", "kind": "team"})
	wsID := ws["id"].(string)

	// 自动补全：以 liu 开头的排前面，包含 liu 的其后；已是成员的可排除
	_, sr, _ := doJSON(t, "GET", base+"/api/v1/users/search?q=liu&exclude_workspace="+wsID, adm, nil)
	items := sr["items"].([]any)
	if len(items) != 3 || items[0].(map[string]any)["email"] != "liu.a@test.local" || items[2].(map[string]any)["email"] != "x.liu@test.local" {
		t.Fatalf("search order: %v", items)
	}
	_, sr, _ = doJSON(t, "GET", base+"/api/v1/users/search?q=%25&exclude_workspace="+wsID, adm, nil)
	if n := len(sr["items"].([]any)); n != 0 {
		t.Fatalf("%% must be literal, got %d", n)
	}

	ids := map[string]string{}
	for _, it := range items {
		m := it.(map[string]any)
		ids[m["email"].(string)] = m["id"].(string)
		if code, _, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members", adm, map[string]any{"user_id": m["id"], "role": "viewer"}); code != 200 {
			t.Fatalf("invite: %d", code)
		}
	}
	// 已加入的不再出现在补全里
	_, sr, _ = doJSON(t, "GET", base+"/api/v1/users/search?q=liu&exclude_workspace="+wsID, adm, nil)
	if n := len(sr["items"].([]any)); n != 0 {
		t.Fatalf("members must be excluded, got %d", n)
	}

	roles := func() map[string]string {
		_, d, _ := doJSON(t, "GET", base+"/api/v1/workspaces/"+wsID+"/members", adm, nil)
		out := map[string]string{}
		for _, it := range d["items"].([]any) {
			m := it.(map[string]any)
			out[m["email"].(string)] = m["role"].(string)
		}
		return out
	}
	batch := func(body map[string]any) (int, map[string]any) {
		code, out, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members/batch", adm, body)
		return code, out
	}
	// 批量 viewer → editor（含所有者：所有者被跳过）
	all := []string{ids["liu.a@test.local"], ids["liu.b@test.local"], ids["x.liu@test.local"], lg["user_id"].(string)}
	if lu, ok := lg["user"].(map[string]any); ok {
		all[3], _ = lu["id"].(string)
	}
	code, out := batch(map[string]any{"action": "set_role", "role": "editor", "user_ids": all})
	if code != 200 || out["done"].(float64) != 3 || len(out["skipped"].([]any)) != 1 {
		t.Fatalf("batch set_role: %d %v", code, out)
	}
	r := roles()
	if r["liu.a@test.local"] != "editor" || r["x.liu@test.local"] != "editor" || r[cfg.AdminEmail] != "owner" {
		t.Fatalf("roles after batch: %v", r)
	}
	// 单个修改
	if code, _ := batch(map[string]any{"action": "set_role", "role": "admin", "user_ids": []string{ids["liu.b@test.local"]}}); code != 200 || roles()["liu.b@test.local"] != "admin" {
		t.Fatalf("single set_role")
	}
	// 角色校验
	if code, _ := batch(map[string]any{"action": "set_role", "role": "owner", "user_ids": all}); code != 400 {
		t.Fatalf("owner role must be refused: %d", code)
	}
	if code, _ := batch(map[string]any{"action": "bogus", "user_ids": all}); code != 400 {
		t.Fatalf("bad action: %d", code)
	}
	// 批量移除（所有者不会被移除）
	code, out = batch(map[string]any{"action": "remove", "user_ids": all})
	if code != 200 || out["done"].(float64) != 3 {
		t.Fatalf("batch remove: %d %v", code, out)
	}
	r = roles()
	if len(r) != 1 || r[cfg.AdminEmail] != "owner" {
		t.Fatalf("after remove: %v", r)
	}
	// 被移除者失去访问权
	_, ul, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": "liu.a@test.local", "password": "UserPass123!"})
	if utok, _ := ul["token"].(string); utok != "" {
		if code, _, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members/batch", utok, map[string]any{"action": "remove", "user_ids": all}); code != 403 {
			t.Fatalf("non-manager must be refused: %d", code)
		}
	}
}
