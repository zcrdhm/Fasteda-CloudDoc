package server_test

import (
	"net/url"
	"testing"
)

// revBytes 取某个历史版本的内容（下载链接 → blob）。
func revBytes(t *testing.T, base, tok, id, revID string) []byte {
	t.Helper()
	_, d, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/revisions/"+revID+"/download", tok, nil)
	u, _ := d["url"].(string)
	if u == "" {
		t.Fatalf("no revision url: %v", d)
	}
	c, b, _ := rawGet(t, base+u, tok)
	if c != 200 {
		t.Fatalf("revision blob: %d", c)
	}
	return b
}

// 读写外链 → 在线编辑会话 → 文本接口（凭 session）；只读外链的会话不可写；自动保存合并版本；编辑在场。
func TestShareEditSessionAndTextAPI(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "share-edit", "kind": "team"})
	root := ws["root_id"].(string)
	id := uploadFile(t, base, adm, root, "share.md", []byte("hello\n"))
	tu := base + "/api/v1/nodes/" + id + "/text"

	revCount := func() int {
		_, rv, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/revisions", adm, nil)
		items, _ := rv["items"].([]any)
		return len(items)
	}

	// 读写外链
	share := postJSON(t, base+"/api/v1/nodes/"+id+"/shares", adm, map[string]any{"permission": "edit", "allow_download": true, "expire_hours": 24})
	opened := postJSON(t, base+"/api/v1/shares/"+share["token"].(string)+"/open", "", map[string]any{})
	stok := opened["token"].(string)

	// 外链身份可以读文本
	code, g, _ := doJSON(t, "GET", tu, stok, nil)
	if code != 200 || g["can_edit"] != true {
		t.Fatalf("share get text: %d %v", code, g)
	}
	// 外链身份可以创建编辑会话
	code, sess, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+id+"/office/session", stok, map[string]any{})
	if code != 200 || sess["editor_mode"] != "builtin_text" {
		t.Fatalf("share office session: %d %v", code, sess)
	}
	sid := ""
	if u, err := url.Parse(sess["editor_url"].(string)); err == nil {
		sid = u.Query().Get("session")
	}
	if sid == "" {
		t.Fatalf("no session in editor_url: %v", sess["editor_url"])
	}
	q := "?session=" + url.QueryEscape(sid)

	// 无登录 Cookie / 无 Token，仅凭编辑会话读取与保存
	code, g, _ = doJSON(t, "GET", tu+q, "", nil)
	if code != 200 || g["text"] != "hello\n" {
		t.Fatalf("session get: %d %v", code, g)
	}
	rev := g["revision_id"].(string)
	before := revCount()

	// 手动保存：新建版本
	code, mp := putText(t, tu+q+"&base="+url.QueryEscape(rev), "", []byte("manual one\n"))
	if code != 200 {
		t.Fatalf("session put: %d %v", code, mp)
	}
	manualRev := mp["revision_id"].(string)
	afterManual := revCount()
	if afterManual != before+1 {
		t.Fatalf("manual save should add one revision: %d -> %d", before, afterManual)
	}
	_, g, _ = doJSON(t, "GET", tu+q, "", nil)
	rev = g["revision_id"].(string)

	// 自动保存：首次自动保存新建一个自动版本，之后 10 分钟内合并进它，不再新增版本
	for i, body := range []string{"auto a\n", "auto b\n", "auto c\n"} {
		c, p := putText(t, tu+q+"&auto=1&base="+url.QueryEscape(rev), "", []byte(body))
		if c != 200 {
			t.Fatalf("auto save %d: %d %v", i, c, p)
		}
		rev = p["revision_id"].(string)
	}
	if n := revCount(); n != afterManual+1 {
		t.Fatalf("auto saves should coalesce into one revision: revisions %d -> %d", afterManual, n)
	}
	// 手动保存的版本不得被自动保存覆盖：其内容仍可从历史版本取回
	if got := revBytes(t, base, adm, id, manualRev); string(got) != "manual one\n" {
		t.Fatalf("manual revision was overwritten by autosave: %q", got)
	}
	_, g, _ = doJSON(t, "GET", tu, adm, nil)
	if g["text"] != "auto c\n" {
		t.Fatalf("latest content lost: %q", g["text"])
	}

	// 手动保存仍然新建版本
	_, g, _ = doJSON(t, "GET", tu+q, "", nil)
	if c, _ := putText(t, tu+q+"&base="+url.QueryEscape(g["revision_id"].(string)), "", []byte("manual two\n")); c != 200 {
		t.Fatalf("manual two: %d", c)
	}
	if n := revCount(); n != afterManual+2 {
		t.Fatalf("manual save after auto should add a revision: %d", n)
	}

	// 编辑在场：凭会话可以心跳
	if code, _, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+id+"/office/presence"+q, "", map[string]any{"client": "share-edit-tab-1"}); code != 200 {
		t.Fatalf("presence with session: %d", code)
	}

	// 只读外链：会话为只读，不能保存
	vshare := postJSON(t, base+"/api/v1/nodes/"+id+"/shares", adm, map[string]any{"permission": "view", "allow_download": false, "expire_hours": 24})
	vopen := postJSON(t, base+"/api/v1/shares/"+vshare["token"].(string)+"/open", "", map[string]any{})
	_, vsess, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+id+"/office/session", vopen["token"].(string), map[string]any{})
	vu, _ := url.Parse(vsess["editor_url"].(string))
	vq := "?session=" + url.QueryEscape(vu.Query().Get("session"))
	if code, _, _ := doJSON(t, "GET", tu+vq, "", nil); code != 200 {
		t.Fatalf("view session should read: %d", code)
	}
	if c, _ := putText(t, tu+vq+"&base="+url.QueryEscape(rev), "", []byte("hack\n")); c == 200 {
		t.Fatalf("view session must not save")
	}

	// 无效会话 / 错误节点：拒绝
	if c, _, _ := doJSON(t, "GET", tu+"?session=bogus", "", nil); c != 401 {
		t.Fatalf("bogus session: %d", c)
	}
	other := uploadFile(t, base, adm, root, "other.md", []byte("x\n"))
	if c, _, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+other+"/text"+q, "", nil); c != 401 {
		t.Fatalf("session must be bound to its node: %d", c)
	}
}
