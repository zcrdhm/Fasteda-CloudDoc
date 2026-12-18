package server_test

import (
	"bytes"
	"net/http"
	"testing"
)

// uploadWithPolicy 走完整上传流程（init → PUT blob → complete），init 失败时不再上传。
func uploadWithPolicy(t *testing.T, base, tok, parentID, name string, content []byte, extra map[string]any) (int, map[string]any, map[string]any) {
	t.Helper()
	body := map[string]any{"filename": name, "size": len(content), "content_hash": sha256Hex(content)}
	for k, v := range extra {
		body[k] = v
	}
	code, up, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+parentID+"/uploads", tok, body)
	if code != 200 {
		return code, up, nil
	}
	uid := up["upload_id"].(string)
	req, _ := http.NewRequest(http.MethodPut, base+"/api/v1/uploads/"+uid+"/blob?token="+up["upload_token"].(string), bytes.NewReader(content))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("put blob: %v %v", err, resp)
	}
	resp.Body.Close()
	ccode, done, _ := doJSON(t, "POST", base+"/api/v1/uploads/"+uid+"/complete", tok, map[string]any{})
	return ccode, up, done
}

func TestUploadConflictPolicies(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "conflict-space", "kind": "team"})
	root := ws["root_id"].(string)

	id1 := uploadFile(t, base, adm, root, "aaa.doc", []byte("v1 content"))

	// 默认：拒绝并给出建议名
	code, init, _ := uploadWithPolicy(t, base, adm, root, "aaa.doc", []byte("v2 content"), nil)
	if code != 409 || init["code"] != "name_conflict" || init["suggested_name"] != "aaa_1.doc" || init["existing_id"] != id1 {
		t.Fatalf("default should reject with suggestion: %d %v", code, init)
	}

	// 自动重命名：aaa.doc → aaa_1.doc → aaa_2.doc（序号跳过已存在的名字）
	code, _, done := uploadWithPolicy(t, base, adm, root, "aaa.doc", []byte("v2 content"), map[string]any{"conflict": "rename"})
	if code != 201 || done["name"] != "aaa_1.doc" || done["renamed"] != true || done["overwritten"] != false {
		t.Fatalf("rename #1: %d %v", code, done)
	}
	code, _, done = uploadWithPolicy(t, base, adm, root, "aaa.doc", []byte("v3 content"), map[string]any{"conflict": "rename"})
	if code != 201 || done["name"] != "aaa_2.doc" {
		t.Fatalf("rename #2: %d %v", code, done)
	}

	// 新版本覆盖：同一节点、版本号递增，旧版本保留
	code, _, done = uploadWithPolicy(t, base, adm, root, "aaa.doc", []byte("v4 content"), map[string]any{"conflict": "overwrite"})
	if code != 201 || done["id"] != id1 || done["overwritten"] != true || done["name"] != "aaa.doc" {
		t.Fatalf("overwrite: %d %v", code, done)
	}
	_, revs, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id1+"/revisions", adm, nil)
	items, _ := revs["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("overwrite should keep old version and add a new one, got %v", revs)
	}

	// 旧版 overwrite:true 仍等同覆盖
	if code, _, done = uploadWithPolicy(t, base, adm, root, "aaa.doc", []byte("v5 content"), map[string]any{"overwrite": true}); code != 201 || done["id"] != id1 {
		t.Fatalf("legacy overwrite flag: %d %v", code, done)
	}

	// 非法组合
	if code, _, _ = uploadWithPolicy(t, base, adm, root, "x.txt", []byte("x"), map[string]any{"conflict": "bogus"}); code != 400 {
		t.Fatalf("bogus conflict should be 400, got %d", code)
	}
	if code, _, _ = uploadWithPolicy(t, base, adm, root, "x.txt", []byte("x"), map[string]any{"conflict": "rename", "overwrite": true}); code != 400 {
		t.Fatalf("rename+overwrite should be 400, got %d", code)
	}

	// 无扩展名、点文件、多段扩展名
	uploadFile(t, base, adm, root, "README", []byte("r"))
	uploadFile(t, base, adm, root, ".env", []byte("e"))
	uploadFile(t, base, adm, root, "archive.tar.gz", []byte("z"))
	for _, c := range []struct{ name, want string }{
		{"README", "README_1"}, {".env", ".env_1"}, {"archive.tar.gz", "archive.tar_1.gz"},
	} {
		code, _, done = uploadWithPolicy(t, base, adm, root, c.name, []byte("n"), map[string]any{"conflict": "rename"})
		if code != 201 || done["name"] != c.want {
			t.Fatalf("rename %s: want %s got %d %v", c.name, c.want, code, done)
		}
	}

	// 提交时才判定：init 时不重名，提交前他人已创建同名 → 拒绝策略必须 409（不能静默覆盖）
	up := postJSON(t, base+"/api/v1/nodes/"+root+"/uploads", adm, map[string]any{"filename": "race.txt", "size": 2, "content_hash": sha256Hex([]byte("ab"))})
	uploadFile(t, base, adm, root, "race.txt", []byte("other"))
	req, _ := http.NewRequest(http.MethodPut, base+"/api/v1/uploads/"+up["upload_id"].(string)+"/blob?token="+up["upload_token"].(string), bytes.NewReader([]byte("ab")))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("put blob: %v", err)
	} else {
		resp.Body.Close()
	}
	if code, out, _ := doJSON(t, "POST", base+"/api/v1/uploads/"+up["upload_id"].(string)+"/complete", adm, map[string]any{}); code != 409 {
		t.Fatalf("late conflict must not overwrite silently: %d %v", code, out)
	}

	// 同样的竞争，但策略为重命名：提交时选名，成功
	up = postJSON(t, base+"/api/v1/nodes/"+root+"/uploads", adm, map[string]any{"filename": "r.txt", "size": 2, "content_hash": sha256Hex([]byte("cd")), "conflict": "rename"})
	uploadFile(t, base, adm, root, "r.txt", []byte("other"))
	req, _ = http.NewRequest(http.MethodPut, base+"/api/v1/uploads/"+up["upload_id"].(string)+"/blob?token="+up["upload_token"].(string), bytes.NewReader([]byte("cd")))
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("put blob: %v", err)
	} else {
		resp.Body.Close()
	}
	if code, out, _ := doJSON(t, "POST", base+"/api/v1/uploads/"+up["upload_id"].(string)+"/complete", adm, map[string]any{}); code != 201 || out["name"] != "r_1.txt" {
		t.Fatalf("late rename: %d %v", code, out)
	}
}

func TestUploadOverwriteNeedsEditOnExistingFile(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	const email = "ed@test.local"
	if code, out, _ := doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{"email": email, "display_name": email, "password": "UserPass123!"}); code >= 300 {
		t.Fatalf("create user: %d %v", code, out)
	}
	_, sr, _ := doJSON(t, "GET", base+"/api/v1/users/search?q="+email, adm, nil)
	uid := sr["items"].([]any)[0].(map[string]any)["id"].(string)
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "perm-space", "kind": "team"})
	wsID, root := ws["id"].(string), ws["root_id"].(string)
	if code, out, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members", adm, map[string]any{"user_id": uid, "role": "editor"}); code >= 300 {
		t.Fatalf("invite: %d %v", code, out)
	}
	file := uploadFile(t, base, adm, root, "shared.txt", []byte("original"))
	// 目录上有编辑权限，但原文件单独收紧为只读（不继承）
	if code, out, _ := doJSON(t, "PUT", base+"/api/v1/nodes/"+file+"/acl", adm, map[string]any{
		"inherit_acl": false,
		"entries":     []map[string]any{{"principal_type": "user", "principal_id": uid, "permission": "view"}},
	}); code != 200 {
		t.Fatalf("acl: %d %v", code, out)
	}
	_, lg2, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": email, "password": "UserPass123!"})
	ed := lg2["token"].(string)

	if code, out, _ := uploadWithPolicy(t, base, ed, root, "shared.txt", []byte("new"), map[string]any{"conflict": "overwrite"}); code != 403 {
		t.Fatalf("overwrite of read-only file must be 403: %d %v", code, out)
	}
	code, _, done := uploadWithPolicy(t, base, ed, root, "shared.txt", []byte("new"), map[string]any{"conflict": "rename"})
	if code != 201 || done["name"] != "shared_1.txt" {
		t.Fatalf("rename should still work for the editor: %d %v", code, done)
	}
}
