package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

func putText(t *testing.T, u, tok string, body []byte) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("PUT", u, bytes.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestTextEditorAPI(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{"name": "txt", "kind": "team"})
	root := ws["root_id"].(string)

	// 新建各类文本
	for _, k := range []string{"md", "json", "csv", "html", "txt"} {
		code, d, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+root+"/create-doc", adm, map[string]any{"kind": k})
		if code != 200 && code != 201 {
			t.Fatalf("create %s: %d %v", k, code, d)
		}
	}
	code, d, _ := doJSON(t, "POST", base+"/api/v1/nodes/"+root+"/create-doc", adm, map[string]any{"kind": "txt", "name": "Makefile"})
	if code != 200 && code != 201 || d["name"] != "Makefile" {
		t.Fatalf("create Makefile: %d %v", code, d)
	}

	// UTF-8 + CRLF：往返保持 CRLF
	crlf := []byte("# 标题\r\n第二行\r\n")
	id := uploadFile(t, base, adm, root, "note.md", crlf)
	tu := base + "/api/v1/nodes/" + id + "/text"
	code, g, _ := doJSON(t, "GET", tu, adm, nil)
	if code != 200 {
		t.Fatalf("get: %d %v", code, g)
	}
	if g["lang"] != "markdown" || g["encoding"] != "utf-8" || g["eol"] != "crlf" || g["text"] != "# 标题\n第二行\n" || g["can_edit"] != true {
		t.Fatalf("unexpected get: %v", g)
	}
	rev := g["revision_id"].(string)
	code, p := putText(t, tu+"?base="+rev+"&eol=crlf&enc=utf-8", adm, []byte("新内容\n第二行\n"))
	if code != 200 {
		t.Fatalf("put: %d %v", code, p)
	}
	raw := dlBytes(t, base, adm, id)
	if string(raw) != "新内容\r\n第二行\r\n" {
		t.Fatalf("crlf not preserved: %q", raw)
	}

	// 冲突
	code, p = putText(t, tu+"?base="+rev, adm, []byte("stale"))
	if code != 409 {
		t.Fatalf("expected 409, got %d %v", code, p)
	}
	code, _ = putText(t, tu+"?base="+rev+"&force=1", adm, []byte("forced\n"))
	if code != 200 {
		t.Fatalf("force: %d", code)
	}

	// GBK 往返
	gbk, _ := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("你好，世界\n中文内容测试\n"))
	gid := uploadFile(t, base, adm, root, "gbk.txt", gbk)
	gu := base + "/api/v1/nodes/" + gid + "/text"
	_, g, _ = doJSON(t, "GET", gu, adm, nil)
	if g["text"] != "你好，世界\n中文内容测试\n" || g["encoding"] != "gb18030" {
		t.Fatalf("gbk decode: %v", g)
	}
	grev := g["revision_id"].(string)
	if c, _ := putText(t, gu+"?base="+grev+"&enc=gb18030", adm, []byte("改过的中文\n")); c != 200 {
		t.Fatalf("gbk put: %d", c)
	}
	raw = dlBytes(t, base, adm, gid)
	want, _ := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("改过的中文\n"))
	if !bytes.Equal(raw, want) {
		t.Fatalf("gbk encode mismatch: %x vs %x", raw, want)
	}

	// UTF-16LE BOM
	u16, _ := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte("hello 世界\n"))
	uid := uploadFile(t, base, adm, root, "u16.txt", u16)
	_, g, _ = doJSON(t, "GET", base+"/api/v1/nodes/"+uid+"/text", adm, nil)
	if g["text"] != "hello 世界\n" {
		t.Fatalf("utf16 decode: %v", g)
	}

	// UTF-8 BOM 保留
	bid := uploadFile(t, base, adm, root, "bom.csv", append([]byte{0xEF, 0xBB, 0xBF}, []byte("a,b\n1,2\n")...))
	_, g, _ = doJSON(t, "GET", base+"/api/v1/nodes/"+bid+"/text", adm, nil)
	if g["encoding"] != "utf-8-bom" || g["lang"] != "csv" || g["text"] != "a,b\n1,2\n" {
		t.Fatalf("bom: %v", g)
	}
	brev := g["revision_id"].(string)
	putText(t, base+"/api/v1/nodes/"+bid+"/text?base="+brev+"&enc=utf-8-bom", adm, []byte("x,y\n"))
	raw = dlBytes(t, base, adm, bid)
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("bom lost: %x", raw)
	}

	// 无法编码 → 422
	_, g, _ = doJSON(t, "GET", base+"/api/v1/nodes/"+gid+"/text", adm, nil)
	wrev := g["revision_id"].(string)
	l1, _ := putTextEnc(t, base, adm, gid, wrev, "windows-1252", "中文")
	if l1 != 422 {
		t.Fatalf("unencodable: %d", l1)
	}

	// 二进制 → 415；非文本 → 415；超大 → 413
	binID := uploadFile(t, base, adm, root, "weird.txt", []byte{0, 1, 2, 3, 0, 0, 9, 0})
	if c, _, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+binID+"/text", adm, nil); c != 415 {
		t.Fatalf("binary: %d", c)
	}
	picID := uploadFile(t, base, adm, root, "a.png", []byte("\x89PNG\r\n\x1a\nxxxx"))
	if c, _, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+picID+"/text", adm, nil); c != 415 {
		t.Fatalf("png: %d", c)
	}
	big := bytes.Repeat([]byte("a\n"), 3<<20)
	bigID := uploadFile(t, base, adm, root, "big.log", big)
	if c, out, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+bigID+"/text", adm, nil); c != 413 || out["error"] != "too_large" {
		t.Fatalf("too large: %d %v", c, out)
	}

	// 无扩展名常见文件 / dotfile 识别
	mk := uploadFile(t, base, adm, root, "Dockerfile", []byte("FROM scratch\n"))
	if _, g, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+mk+"/text", adm, nil); g["text"] != "FROM scratch\n" {
		t.Fatalf("dockerfile: %v", g)
	}
	ev := uploadFile(t, base, adm, root, ".env", []byte("A=1\n"))
	if c, _, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+ev+"/text", adm, nil); c != 200 {
		t.Fatalf(".env: %d", c)
	}

	// 只读成员：能读，不能存
	doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{"email": "tv@test.local", "display_name": "tv", "password": "UserPass123!"})
	_, vu, _ := doJSON(t, "GET", base+"/api/v1/users/search?q=tv@", adm, nil)
	vid := vu["items"].([]any)[0].(map[string]any)["id"].(string)
	doJSON(t, "POST", base+"/api/v1/workspaces/"+ws["id"].(string)+"/members", adm, map[string]any{"user_id": vid, "role": "viewer"})
	_, vl, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": "tv@test.local", "password": "UserPass123!"})
	vtok := vl["token"].(string)
	code, g, _ = doJSON(t, "GET", tu, vtok, nil)
	if code != 200 || g["can_edit"] != false {
		t.Fatalf("viewer get: %d %v", code, g)
	}
	_, g, _ = doJSON(t, "GET", tu, adm, nil)
	if c, _ := putText(t, tu+"?base="+g["revision_id"].(string), vtok, []byte("hack")); c != 403 {
		t.Fatalf("viewer put: %d", c)
	}
	if c, _, _ := doJSON(t, "GET", tu, "", nil); c != 401 {
		t.Fatalf("anon: %d", c)
	}
}

func putTextEnc(t *testing.T, base, tok, id, rev, enc, body string) (int, map[string]any) {
	q := url.Values{"base": {rev}, "enc": {enc}}
	return putText(t, base+"/api/v1/nodes/"+id+"/text?"+q.Encode(), tok, []byte(body))
}

func dlBytes(t *testing.T, base, tok, id string) []byte {
	t.Helper()
	_, d, _ := doJSON(t, "GET", base+"/api/v1/nodes/"+id+"/download", tok, nil)
	u, _ := d["url"].(string)
	if u == "" {
		t.Fatalf("no download url: %v", d)
	}
	c, b, _ := rawGet(t, base+u, tok)
	if c != 200 {
		t.Fatalf("blob get: %d", c)
	}
	return b
}
