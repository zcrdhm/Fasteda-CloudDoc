package server_test

import (
	"strings"
	"testing"
)

func TestWatermarkRulesPerSpaceAndFolder(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	_, lg, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	base := srv.URL

	// 租户默认关闭水印
	if code, _, _ := doJSON(t, "PUT", base+"/api/v1/policies", adm, map[string]any{"watermark_enabled": false}); code != 200 {
		t.Fatalf("policy: %d", code)
	}
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "wm-space", "kind": "team"})
	wsID, root := ws["id"].(string), ws["root_id"].(string)
	secret := postJSON(t, base+"/api/v1/nodes/"+root+"/mkdir", adm, map[string]any{"name": "secret"})["id"].(string)
	inner := postJSON(t, base+"/api/v1/nodes/"+secret+"/mkdir", adm, map[string]any{"name": "inner"})["id"].(string)
	open := postJSON(t, base+"/api/v1/nodes/"+root+"/mkdir", adm, map[string]any{"name": "open"})["id"].(string)
	fRoot := uploadFile(t, base, adm, root, "r.txt", []byte("root file"))
	fSecret := uploadFile(t, base, adm, inner, "s.txt", []byte("secret file"))
	fOpen := uploadFile(t, base, adm, open, "o.txt", []byte("open file"))

	wmOf := func(id string) map[string]any {
		_, pv, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/preview", adm, nil)
		m, _ := pv["watermark"].(map[string]any)
		return m
	}
	for _, id := range []string{fRoot, fSecret, fOpen} {
		if wmOf(id) != nil {
			t.Fatal("no watermark expected before any rule")
		}
	}

	put := func(node, mode string, extra map[string]any) int {
		body := map[string]any{"node_id": node, "mode": mode}
		for k, v := range extra {
			body[k] = v
		}
		code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+wsID+"/watermark", adm, body)
		return code
	}
	// 目录规则：secret 目录强制水印，自定义文案；其子目录里的文件继承
	if code := put(secret, "on", map[string]any{"text": "机密 {email}", "opacity": 0.3, "on_download": true}); code != 200 {
		t.Fatalf("put folder rule: %d", code)
	}
	m := wmOf(fSecret)
	if m == nil || m["enabled"] != true || !strings.HasPrefix(m["rendered"].(string), "机密 ") || m["opacity"].(float64) != 0.3 || m["on_download"] != true {
		t.Fatalf("nested file must inherit folder rule: %v", m)
	}
	if wmOf(fRoot) != nil || wmOf(fOpen) != nil {
		t.Fatal("files outside the folder must be unaffected")
	}

	// 空间规则：整个空间开启；open 目录显式关闭；inner 子目录规则覆盖父目录
	if code := put("", "on", nil); code != 200 {
		t.Fatalf("workspace rule: %d", code)
	}
	if code := put(open, "off", map[string]any{"text": "ignored"}); code != 200 {
		t.Fatalf("off rule: %d", code)
	}
	if wmOf(fRoot) == nil {
		t.Fatal("workspace-level rule must apply to root file")
	}
	if wmOf(fOpen) != nil {
		t.Fatal("folder 'off' must beat workspace 'on'")
	}
	if code := put(inner, "off", nil); code != 200 {
		t.Fatal("inner off")
	}
	if wmOf(fSecret) != nil {
		t.Fatal("nearest folder rule must win over the parent's")
	}

	// 查询：规则列表带路径
	code, got, _ := doJSON(t, "GET", base+"/api/v1/admin/workspaces/"+wsID+"/watermark", adm, nil)
	if code != 200 {
		t.Fatalf("get rules: %d", code)
	}
	rules := got["folder_rules"].([]any)
	if len(rules) != 3 || rules[0].(map[string]any)["path"] != "/open" {
		t.Fatalf("rules: %v", rules)
	}
	if got["workspace_rule"] == nil {
		t.Fatal("workspace rule missing")
	}

	// 校验
	if put("", "bogus", nil) != 400 || put(fRoot, "on", nil) != 400 || put("", "on", map[string]any{"opacity": 5}) != 400 {
		t.Fatal("invalid rules must be rejected")
	}
	// inherit 删除
	if put(secret, "inherit", nil) != 200 || put(inner, "inherit", nil) != 200 {
		t.Fatal("inherit")
	}
	if m := wmOf(fSecret); m == nil || strings.HasPrefix(m["rendered"].(string), "机密") {
		t.Fatalf("after removing folder rules the workspace rule applies: %v", m)
	}

	// 管理端空间总览包含水印概况，且普通用户不能访问
	_, list, _ := doJSON(t, "GET", base+"/api/v1/admin/workspaces?kind=team", adm, nil)
	found := false
	for _, it := range list["items"].([]any) {
		x := it.(map[string]any)
		if x["id"] == wsID {
			found = true
			if x["watermark"].(map[string]any)["mode"] != "on" || x["watermark"].(map[string]any)["folder_rules"].(float64) != 1 {
				t.Fatalf("overview watermark summary: %v", x["watermark"])
			}
		}
	}
	if !found {
		t.Fatal("space missing from admin overview")
	}
	_, _, _ = doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{"email": "u1@test.local", "display_name": "u1", "password": "UserPass123!"})
	_, ul, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": "u1@test.local", "password": "UserPass123!"})
	if utok, _ := ul["token"].(string); utok != "" {
		if code, _, _ := doJSON(t, "GET", base+"/api/v1/admin/workspaces", utok, nil); code != 403 {
			t.Fatalf("non-admin must be refused: %d", code)
		}
		if code, _, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+wsID+"/watermark", utok, map[string]any{"mode": "off"}); code != 403 {
			t.Fatalf("non-admin must not edit rules: %d", code)
		}
	}
}
