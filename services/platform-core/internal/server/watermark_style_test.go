package server_test

import (
	"net/url"
	"testing"
)

// 水印样式（倾斜角度 / 横纵间距 / 字号）：租户默认 → 空间规则 → 目录规则逐级覆盖；越界参数被拒绝；
// 下载链接带上样式并受签名保护。
func TestWatermarkStyleInheritance(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)

	// 默认值
	_, pol, _ := doJSON(t, "GET", base+"/api/v1/policies", adm, nil)
	w := pol["watermark"].(map[string]any)
	if w["angle"].(float64) != -28 || w["gap_x"].(float64) != 60 || w["gap_y"].(float64) != 50 || w["font_size"].(float64) != 14 {
		t.Fatalf("defaults: %v", w)
	}

	// 租户默认：开启，改为 45° / 间距 100×80 / 字号 20（含越界值被收敛）
	if code, out, _ := doJSON(t, "PUT", base+"/api/v1/policies", adm, map[string]any{
		"watermark_enabled": true, "watermark_on_download": true,
		"watermark_angle": 405.0, "watermark_gap_x": 100, "watermark_gap_y": 99999, "watermark_font_size": 20,
	}); code != 200 {
		t.Fatalf("policy put: %d %v", code, out)
	}
	_, pol, _ = doJSON(t, "GET", base+"/api/v1/policies", adm, nil)
	w = pol["watermark"].(map[string]any)
	if w["angle"].(float64) != 45 || w["gap_x"].(float64) != 100 || w["gap_y"].(float64) != 600 || w["font_size"].(float64) != 20 {
		t.Fatalf("tenant style: %v", w)
	}

	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "wm-style", "kind": "team"})
	wsID, root := ws["id"].(string), ws["root_id"].(string)
	sub := postJSON(t, base+"/api/v1/nodes/"+root+"/mkdir", adm, map[string]any{"name": "sub"})["id"].(string)
	fRoot := uploadFile(t, base, adm, root, "r.txt", []byte("x"))
	fSub := uploadFile(t, base, adm, sub, "s.txt", []byte("y"))
	wmOf := func(id string) map[string]any {
		_, pv, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/preview", adm, nil)
		m, _ := pv["watermark"].(map[string]any)
		return m
	}
	put := func(node string, body map[string]any) (int, map[string]any) {
		body["node_id"] = node
		code, out, _ := doJSON(t, "PUT", base+"/api/v1/admin/workspaces/"+wsID+"/watermark", adm, body)
		return code, out
	}

	// 没有规则：沿用租户默认
	if m := wmOf(fRoot); m["angle"].(float64) != 45 || m["gap_x"].(float64) != 100 {
		t.Fatalf("no rule should inherit tenant style: %v", m)
	}
	// 空间规则只改角度（-60），间距沿用租户
	if code, out := put("", map[string]any{"mode": "on", "angle": -60.0}); code != 200 {
		t.Fatalf("ws rule: %d %v", code, out)
	}
	m := wmOf(fRoot)
	if m["angle"].(float64) != -60 || m["gap_x"].(float64) != 100 || m["gap_y"].(float64) != 600 || m["font_size"].(float64) != 20 {
		t.Fatalf("workspace rule should override only the angle: %v", m)
	}
	// 目录规则改间距与字号，角度沿用空间规则的 -60；注意 angle=0 是合法的有效值
	if code, out := put(sub, map[string]any{"mode": "on", "gap_x": 10, "gap_y": 0, "font_size": 30}); code != 200 {
		t.Fatalf("folder rule: %d %v", code, out)
	}
	m = wmOf(fSub)
	if m["angle"].(float64) != 45 || m["gap_x"].(float64) != 10 || m["gap_y"].(float64) != 0 || m["font_size"].(float64) != 30 {
		// 目录规则之上没有“空间规则”继承：规则查找是“最近的一条生效”，未设置字段回落租户默认
		t.Fatalf("folder rule: %v", m)
	}
	if code, _ := put(sub, map[string]any{"mode": "on", "angle": 0.0}); code != 200 {
		t.Fatal("angle 0")
	}
	if m = wmOf(fSub); m["angle"].(float64) != 0 {
		t.Fatalf("angle 0 must be honoured (not treated as unset): %v", m)
	}

	// 越界参数
	for name, body := range map[string]map[string]any{
		"angle":     {"mode": "on", "angle": 181.0},
		"gap_x":     {"mode": "on", "gap_x": -1},
		"gap_y":     {"mode": "on", "gap_y": 601},
		"font_size": {"mode": "on", "font_size": 7},
	} {
		if code, _ := put(sub, body); code != 400 {
			t.Fatalf("%s out of range should be 400, got %d", name, code)
		}
	}

	// 管理端读取：规则与租户默认都带样式
	_, got, _ := doJSON(t, "GET", base+"/api/v1/admin/workspaces/"+wsID+"/watermark", adm, nil)
	td := got["tenant_default"].(map[string]any)
	if td["angle"].(float64) != 45 || td["font_size"].(float64) != 20 {
		t.Fatalf("tenant_default: %v", td)
	}
	if wr := got["workspace_rule"].(map[string]any); wr["angle"].(float64) != -60 {
		t.Fatalf("workspace_rule: %v", wr)
	}

	// 清除规则 → 恢复沿用租户
	if code, _ := put(sub, map[string]any{"mode": "inherit"}); code != 200 {
		t.Fatal("inherit")
	}
	if m = wmOf(fSub); m["angle"].(float64) != -60 {
		t.Fatalf("after clearing folder rule should follow workspace rule: %v", m)
	}

	// 下载链接：水印文案与样式一起签名，改动任何一项都会失效
	_, d, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+fRoot+"/download", adm, nil)
	u, _ := d["url"].(string)
	pu, err := url.Parse(u)
	if err != nil || pu.Query().Get("wms") != "-60,100,600,20" {
		t.Fatalf("download url should carry style: %q", u)
	}
	q := pu.Query()
	q.Set("wms", "0,0,0,8")
	if c, _, _ := rawGet(t, base+pu.Path+"?"+q.Encode(), adm); c != 403 {
		t.Fatalf("tampered style must be rejected: %d", c)
	}
}
