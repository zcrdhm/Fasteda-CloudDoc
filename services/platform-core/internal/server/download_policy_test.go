package server_test

import (
	"testing"
)

// 禁止下载的文件：目录列表标明 allow_download=false（同步客户端据此不落地）；
// 网页端编辑会话仍可用（不返回下载链接）；原文件下载返回 403。
func TestNoDownloadFileSyncAndOnlineEditing(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "nodl", "kind": "team"})
	root := ws["root_id"].(string)
	_ = uploadFile(t, base, adm, root, "open.md", []byte("# open\n"))
	secret := uploadFile(t, base, adm, root, "secret.md", []byte("# secret\n"))

	childOf := func(name string) map[string]any {
		_, out, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+root+"/children", adm, nil)
		for _, it := range out["items"].([]any) {
			m := it.(map[string]any)
			if m["name"] == name {
				return m
			}
		}
		t.Fatalf("%s not listed", name)
		return nil
	}
	if c := childOf("open.md"); c["allow_download"] != true || c["can_edit"] != true {
		t.Fatalf("default flags: %v", c)
	}

	if code, out, _ := doJSON(t, "PUT", base+"/api/v1/nodes/"+secret+"/acl", adm, map[string]any{"allow_download": false}); code != 200 {
		t.Fatalf("acl: %d %v", code, out)
	}
	c := childOf("secret.md")
	if c["allow_download"] != false || c["can_edit"] != true {
		t.Fatalf("secret flags: %v", c)
	}
	if childOf("open.md")["allow_download"] != true {
		t.Fatal("other files must keep downloads")
	}

	// 网页端编辑会话：可用，但没有下载链接
	code, s, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+secret+"/office/session", adm, map[string]any{})
	if code != 200 || s["editor_mode"] != "builtin_text" || s["mode"] != "edit" {
		t.Fatalf("office session: %d %v", code, s)
	}
	if s["download_url"] != "" {
		t.Fatalf("no-download file must not expose a download url: %v", s["download_url"])
	}
	if c, _, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+secret+"/download", adm, nil); c != 403 {
		t.Fatalf("download must be 403, got %d", c)
	}
}
