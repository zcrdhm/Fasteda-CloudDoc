package server_test

import "testing"

func TestOrgUnitMembersBatch(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	var ids []string
	for _, e := range []string{"liu1@test.local", "liu2@test.local", "zhang@test.local"} {
		doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{"email": e, "display_name": e, "password": "UserPass123!"})
		_, sr, _ := doJSON(t, "GET", base+"/api/v1/users/search?q="+e, adm, nil)
		ids = append(ids, sr["items"].([]any)[0].(map[string]any)["id"].(string))
	}
	_, o, _ := doJSON(t, "POST", base+"/api/v1/admin/org-units", adm, map[string]any{"name": "销售部"})
	org := o["id"].(string)
	batch := func(action string, body map[string]any) map[string]any {
		body["action"] = action
		code, out, _ := doJSON(t, "POST", base+"/api/v1/admin/org-units/"+org+"/members/batch", adm, body)
		if code != 200 {
			t.Fatalf("%s: %d %v", action, code, out)
		}
		return out
	}
	// 按 id + 按邮箱（大小写不敏感）+ 不存在的邮箱
	r := batch("add", map[string]any{"user_ids": ids[:1], "emails": []string{"LIU2@test.local", "nobody@test.local"}})
	if r["done"].(float64) != 2 || len(r["skipped"].([]any)) != 1 {
		t.Fatalf("add: %v", r)
	}
	// 重复添加被跳过
	r = batch("add", map[string]any{"user_ids": ids[:1]})
	if r["done"].(float64) != 0 || len(r["skipped"].([]any)) != 1 {
		t.Fatalf("re-add: %v", r)
	}
	// 搜索可排除已在部门的用户
	_, sr, _ := doJSON(t, "GET", base+"/api/v1/users/search?q=test.local&exclude_org="+org, adm, nil)
	for _, it := range sr["items"].([]any) {
		if e := it.(map[string]any)["email"].(string); e == "liu1@test.local" || e == "liu2@test.local" {
			t.Fatalf("exclude_org not applied: %s", e)
		}
	}
	// 列表带人数
	_, ol, _ := doJSON(t, "GET", base+"/api/v1/admin/org-units", adm, nil)
	if ol["items"].([]any)[0].(map[string]any)["member_count"].(float64) != 2 {
		t.Fatalf("member_count: %v", ol)
	}
	r = batch("remove", map[string]any{"user_ids": ids}) // liu1、liu2 在部门；zhang 不在
	if r["done"].(float64) != 2 || len(r["skipped"].([]any)) != 1 {
		t.Fatalf("remove: %v", r)
	}
	_, ml, _ := doJSON(t, "GET", base+"/api/v1/admin/org-units/"+org+"/members", adm, nil)
	if len(ml["items"].([]any)) != 0 {
		t.Fatalf("remaining: %v", ml)
	}
	if code, _, _ := doJSON(t, "POST", base+"/api/v1/admin/org-units/nope/members/batch", adm, map[string]any{"action": "add"}); code != 404 {
		t.Fatalf("unknown org: %d", code)
	}
}
