package server_test

import "testing"

// 企业公共库自动加入的成员不是「手动设置」：全体成员授权可以抬高他们；手动设置的人不受影响。
func TestCompanySpaceEveryoneGrant(t *testing.T) {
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
	c1 := mkUser("c1@test.local")
	mkUser("c2@test.local")

	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "company-lib", "kind": "company"})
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
	login := func(email string) {
		_, l, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": email, "password": "UserPass123!"})
		doJSON(t, "GET", base+"/api/v1/me", l["token"].(string), nil)
	}
	// 自动加入公共库（默认角色 viewer）
	login("c1@test.local")
	login("c2@test.local")
	if r := roles(); r["c1@test.local"] != "viewer" || r["c2@test.local"] != "viewer" {
		t.Fatalf("company space auto-enroll: %v", r)
	}
	// 手动把 c1 固定为 viewer 之前，先授权全体成员 editor：自动加入的成员应被抬高
	if code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+wsID+"/org-grants", adm, map[string]any{"org_id": "__everyone__", "role": "editor"}); code != 200 {
		t.Fatal("grant everyone")
	}
	if r := roles(); r["c1@test.local"] != "editor" || r["c2@test.local"] != "editor" {
		t.Fatalf("auto-enrolled members must follow the everyone grant: %v", r)
	}
	// 手动设置 c1 为 viewer：优先于全体成员授权
	doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members/batch", adm, map[string]any{"action": "set_role", "role": "viewer", "user_ids": []string{c1}})
	if r := roles(); r["c1@test.local"] != "viewer" || r["c2@test.local"] != "editor" {
		t.Fatalf("manual viewer must beat the everyone grant: %v", r)
	}
	// 新用户登录后自动加入，也应是 editor 而不是被默认 viewer 压住
	mkUser("c3@test.local")
	login("c3@test.local")
	if roles()["c3@test.local"] != "editor" {
		t.Fatalf("new user must get the everyone role: %v", roles())
	}
}
