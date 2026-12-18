package server_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeZip(t *testing.T, marker string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("word/document.xml")
	_, _ = io.WriteString(w, "<doc>"+marker+"</doc>")
	_ = zw.Close()
	return buf.Bytes()
}

func putRaw(t *testing.T, url, token string, body []byte) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("PUT", url, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

// 内置 Office 编辑：运行时静态托管 + 会话模式 + 保存（版本、冲突、旧格式另存）。
func TestInBrowserOffice(t *testing.T) {
	outer := t.TempDir()
	rt := filepath.Join(outer, "runtime")
	must := func(p, content string) {
		full := filepath.Join(outer, p)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("runtime/web-apps/apps/api/documents/api.js", "window.DocsAPI={};")
	must("runtime/wasm/x2t/x2t.wasm", "\x00asm")
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte("console.log('hello-from-gz')"))
	_ = zw.Close()
	must("runtime/sdkjs/word/sdk-all-min.js", "console.log('plain')")
	must("runtime/sdkjs/word/sdk-all-min.js.gz", gz.String())
	must("secret.txt", "top-secret")
	t.Setenv("FASTEDA_OFFICE_RUNTIME_DIR", rt)

	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)

	// --- 运行时静态资源（公开、带类型、可 gzip、不可穿越）
	c, body, h := rawGet(t, base+"/office-runtime/web-apps/apps/api/documents/api.js", "")
	if c != 200 || !strings.Contains(string(body), "DocsAPI") || !strings.HasPrefix(h.Get("Content-Type"), "application/javascript") {
		t.Fatalf("runtime js: %d %q %q", c, body, h.Get("Content-Type"))
	}
	if c, _, h := rawGet(t, base+"/office-runtime/wasm/x2t/x2t.wasm", ""); c != 200 || h.Get("Content-Type") != "application/wasm" {
		t.Fatalf("wasm: %d %q", c, h.Get("Content-Type"))
	}
	req, _ := http.NewRequest("GET", base+"/office-runtime/sdkjs/word/sdk-all-min.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	tr := &http.Transport{DisableCompression: true}
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected pre-compressed gzip, got %q", resp.Header.Get("Content-Encoding"))
	}
	zr, _ := gzip.NewReader(resp.Body)
	plain, _ := io.ReadAll(zr)
	resp.Body.Close()
	if !strings.Contains(string(plain), "hello-from-gz") {
		t.Fatalf("gzip body: %q", plain)
	}
	for _, p := range []string{"/office-runtime/../secret.txt", "/office-runtime/%2e%2e/secret.txt", "/office-runtime/", "/office-runtime/nope.js"} {
		if c, _, _ := rawGet(t, base+p, ""); c == 200 {
			t.Fatalf("%s must not be served", p)
		}
	}
	// 宿主页是静态的，不泄露任何数据
	if c, b, _ := rawGet(t, base+"/office-wasm/anything", ""); c != 200 || !strings.Contains(string(b), "DocsAPI") {
		t.Fatalf("host page: %d", c)
	}

	// --- 新建三种文档并确认它们是合法 zip
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "oo", "kind": "team"})
	wsID, root := ws["id"].(string), ws["root_id"].(string)
	ids := map[string]string{}
	for _, k := range []string{"docx", "xlsx", "pptx"} {
		code, d, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+root+"/create-doc", adm, map[string]any{"kind": k, "name": "t." + k})
		if code != 201 {
			t.Fatalf("create %s: %d %v", k, code, d)
		}
		ids[k] = d["id"].(string)
		_, dl, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+ids[k]+"/download", adm, nil)
		_, raw, _ := rawGet(t, base+dl["url"].(string), adm)
		if _, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw))); err != nil {
			t.Fatalf("blank %s is not a valid zip: %v", k, err)
		}
	}

	// --- 会话：docx/xlsx/pptx 走内置编辑器
	for k, id := range ids {
		_, s, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+id+"/office/session", adm, map[string]any{})
		if s["editor_mode"] != "wasm_office" || s["editor_url"] != "/office-wasm/"+id {
			t.Fatalf("%s session: %v", k, s)
		}
		w := s["wasm"].(map[string]any)
		if w["can_edit"] != true || w["revision_id"] == "" || w["runtime_url"] != "/office-runtime" {
			t.Fatalf("%s wasm info: %v", k, w)
		}
	}
	// .doc 暂不支持：给出明确提示而不是乱码
	docID := uploadFile(t, base, adm, root, "old.doc", []byte("\xd0\xcf\x11\xe0 legacy"))
	_, s, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+docID+"/office/session", adm, map[string]any{})
	if s["editor_mode"] != "office_needs_ds" || !strings.Contains(s["message"].(string), ".docx") {
		t.Fatalf(".doc session: %v", s)
	}
	// 旧格式 xls 可打开，但保存时要另存为 xlsx
	xlsID := uploadFile(t, base, adm, root, "legacy.xls", []byte("\xd0\xcf\x11\xe0 legacy-xls"))
	_, s, _ = doJSON(t, "POST", base+"/api/v1/nodes/"+xlsID+"/office/session", adm, map[string]any{})
	if s["editor_mode"] != "wasm_office" || s["wasm"].(map[string]any)["save_as"] != "xlsx" {
		t.Fatalf(".xls session: %v", s)
	}

	// --- 保存：新版本、冲突检测、强制覆盖、非法内容
	did := ids["docx"]
	_, s, _ = doJSON(t, "POST", base+"/api/v1/nodes/"+did+"/office/session", adm, map[string]any{})
	rev0 := s["wasm"].(map[string]any)["revision_id"].(string)
	url := base + "/api/v1/nodes/" + did + "/office/content"

	code, out := putRaw(t, url+"?base="+rev0, adm, fakeZip(t, "v2"))
	if code != 200 || out["revision_id"] == nil || out["revision_id"] == rev0 {
		t.Fatalf("save: %d %v", code, out)
	}
	rev1 := out["revision_id"].(string)
	_, dl, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+did+"/download", adm, nil)
	_, saved, _ := rawGet(t, base+dl["url"].(string), adm)
	zr2, err := zip.NewReader(bytes.NewReader(saved), int64(len(saved)))
	if err != nil || !bytes.Contains(readZipFile(t, zr2, "word/document.xml"), []byte("v2")) {
		t.Fatalf("saved content mismatch: %v", err)
	}
	// 基于旧版本再保存 → 409；force=1 覆盖
	if code, out := putRaw(t, url+"?base="+rev0, adm, fakeZip(t, "v3")); code != 409 || out["current_revision_id"] != rev1 {
		t.Fatalf("expected conflict: %d %v", code, out)
	}
	if code, _ := putRaw(t, url+"?base="+rev0+"&force=1", adm, fakeZip(t, "v3")); code != 200 {
		t.Fatalf("force save: %d", code)
	}
	_, revs, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+did+"/revisions", adm, nil)
	if n := len(revs["items"].([]any)); n != 3 {
		t.Fatalf("revisions: %d", n)
	}
	// 不是 Office 文档（非 zip）不能写入，避免把空内容/错误内容覆盖进去
	if code, _ := putRaw(t, url, adm, []byte("not a zip")); code != 400 {
		t.Fatalf("non-zip: %d", code)
	}
	if code, _ := putRaw(t, url, adm, nil); code != 400 {
		t.Fatalf("empty: %d", code)
	}
	// 文本文件不走这个接口
	txtID := uploadFile(t, base, adm, root, "a.txt", []byte("hello"))
	if code, _ := putRaw(t, base+"/api/v1/nodes/"+txtID+"/office/content", adm, fakeZip(t, "x")); code != 415 {
		t.Fatalf("txt: %d", code)
	}
	// 未登录
	if code, _ := putRaw(t, url, "", fakeZip(t, "x")); code != 401 {
		t.Fatalf("anon: %d", code)
	}

	// --- 旧格式另存：原文件不变，新建 xlsx；as 必须与源格式匹配
	xurl := base + "/api/v1/nodes/" + xlsID + "/office/content"
	if code, _ := putRaw(t, xurl+"?as=pptx", adm, fakeZip(t, "x")); code != 400 {
		t.Fatalf("bad target: %d", code)
	}
	code, out = putRaw(t, xurl+"?as=xlsx", adm, fakeZip(t, "converted"))
	if code != 201 || out["converted"] != true || out["name"] != "legacy.xlsx" || out["id"] == xlsID {
		t.Fatalf("save-as: %d %v", code, out)
	}
	_, dl, _ = doJSON(t, "GET", base+"/api/v1/nodes/"+xlsID+"/download", adm, nil)
	if _, b, _ := rawGet(t, base+dl["url"].(string), adm); !bytes.Contains(b, []byte("legacy-xls")) {
		t.Fatalf("original .xls must stay untouched")
	}
	// 再次另存：同名自动加后缀
	if code, out = putRaw(t, xurl+"?as=xlsx", adm, fakeZip(t, "again")); code != 201 || out["name"] == "legacy.xlsx" {
		t.Fatalf("second save-as should not clobber: %d %v", code, out)
	}

	// --- 权限：只读成员不能保存，也不能另存
	_, _, _ = doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{"email": "viewer@test.local", "display_name": "v", "password": "UserPass123!"})
	_, vu, _ := doJSON(t, "GET", base+"/api/v1/users/search?q=viewer", adm, nil)
	vid := vu["items"].([]any)[0].(map[string]any)["id"]
	if code, _, _ := doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members", adm, map[string]any{"user_id": vid, "role": "viewer"}); code != 200 {
		t.Fatalf("invite viewer: %d", code)
	}
	_, vl, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": "viewer@test.local", "password": "UserPass123!"})
	vtok := vl["token"].(string)
	if code, _ := putRaw(t, url, vtok, fakeZip(t, "evil")); code != 403 {
		t.Fatalf("viewer save: %d", code)
	}
	if code, _ := putRaw(t, xurl+"?as=xlsx", vtok, fakeZip(t, "evil")); code != 403 {
		t.Fatalf("viewer save-as: %d", code)
	}
	_, vs, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+did+"/office/session", vtok, map[string]any{})
	if vs["editor_mode"] != "wasm_office" || vs["wasm"].(map[string]any)["can_edit"] != false {
		t.Fatalf("viewer session must be read-only: %v", vs)
	}

	// --- 在场：多人同时打开时，名单里能看到所有人，且能区分“正在编辑”
	pres := base + "/api/v1/nodes/" + did + "/office/presence"
	if code, _, _ := doJSON(t, "POST", pres, adm, map[string]any{"client": "x"}); code != 400 {
		t.Fatalf("short client id must be rejected: %d", code)
	}
	_, p1, _ := doJSON(t, "POST", pres, adm, map[string]any{"client": "admin-tab-aaaa", "editing": true})
	_, p2, _ := doJSON(t, "POST", pres, vtok, map[string]any{"client": "viewer-tab-bbbb"})
	_, _, _ = doJSON(t, "POST", pres, adm, map[string]any{"client": "admin-tab-cccc"}) // 同一人开第二个窗口
	_, p3, _ := doJSON(t, "POST", pres, vtok, map[string]any{"client": "viewer-tab-bbbb"})
	if us := p1["users"].([]any); len(us) != 1 {
		t.Fatalf("first heartbeat should list only self: %v", p1)
	}
	if us := p2["users"].([]any); len(us) != 2 {
		t.Fatalf("viewer should see 2 people: %v", p2)
	}
	us := p3["users"].([]any)
	if len(us) != 2 || us[0].(map[string]any)["self"] != true {
		t.Fatalf("self should be first: %v", us)
	}
	var adminSeen map[string]any
	for _, u := range us {
		if m := u.(map[string]any); m["self"] != true {
			adminSeen = m
		}
	}
	if adminSeen["editing"] != true || adminSeen["can_edit"] != true || adminSeen["tabs"].(float64) != 2 {
		t.Fatalf("admin should show editing, can_edit, 2 tabs: %v", adminSeen)
	}
	if us[0].(map[string]any)["can_edit"] != false {
		t.Fatalf("viewer must be shown as read-only: %v", us[0])
	}
	if p3["revision_id"] == "" {
		t.Fatalf("revision id missing")
	}
	// 离开后从名单消失
	_, _, _ = doJSON(t, "POST", pres, adm, map[string]any{"client": "admin-tab-aaaa", "leave": true})
	_, _, _ = doJSON(t, "POST", pres, adm, map[string]any{"client": "admin-tab-cccc", "leave": true})
	_, p4, _ := doJSON(t, "POST", pres, vtok, map[string]any{"client": "viewer-tab-bbbb"})
	if us := p4["users"].([]any); len(us) != 1 {
		t.Fatalf("admin should be gone after leaving: %v", p4)
	}
	// 无权限者不能探听
	if code, _, _ := doJSON(t, "POST", pres, "", map[string]any{"client": "anon-tab-zzzz"}); code != 401 {
		t.Fatalf("anonymous presence: %d", code)
	}
}

func readZipFile(t *testing.T, zr *zip.Reader, name string) []byte {
	t.Helper()
	for _, f := range zr.File {
		if f.Name == name {
			rc, _ := f.Open()
			defer rc.Close()
			b, _ := io.ReadAll(rc)
			return b
		}
	}
	t.Fatalf("zip entry %s missing", name)
	return nil
}
