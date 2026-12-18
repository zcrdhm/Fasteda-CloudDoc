package server_test

import (
	"archive/tar"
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

func rawGet(t *testing.T, url, token string) (int, []byte, http.Header) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

func TestClientPairingFlow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FASTEDA_CLIENT_DIR", dir)
	_ = os.WriteFile(filepath.Join(dir, "fasteda-tray-linux-amd64"), []byte("#!fake-linux-binary"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "fasteda-tray-windows-amd64.exe"), []byte("MZfake"), 0o755)
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	tok := lg["token"].(string)

	// info：公开，标出哪些平台可下载
	code, info, _ := doJSON(t, "GET", base+"/api/v1/client/info", "", nil)
	if code != 200 || info["version"] == "" {
		t.Fatalf("info: %d %v", code, info)
	}
	avail := map[string]bool{}
	for _, p := range info["platforms"].([]any) {
		m := p.(map[string]any)
		avail[m["id"].(string)] = m["available"].(bool)
	}
	if !avail["linux-amd64"] || !avail["windows-amd64"] || avail["linux-arm64"] {
		t.Fatalf("availability: %v", avail)
	}
	// 下载：公开；不在白名单的文件名 404；缺失的平台 404
	if c, b, _ := rawGet(t, base+"/downloads/fasteda-tray-linux-amd64", ""); c != 200 || !strings.Contains(string(b), "fake-linux") {
		t.Fatalf("download: %d", c)
	}
	if c, _, _ := rawGet(t, base+"/downloads/fasteda-tray-linux-arm64", ""); c != 404 {
		t.Fatalf("missing platform: %d", c)
	}
	if c, _, _ := rawGet(t, base+"/downloads/..%2Fsecret", ""); c != 404 {
		t.Fatalf("traversal: %d", c)
	}

	// 未登录不能生成配对码 / 下载预配置包
	if c, _, _ := doJSON(t, "POST", base+"/api/v1/client/pair", "", map[string]any{}); c != 401 {
		t.Fatalf("pair unauthenticated: %d", c)
	}
	if c, _, _ := rawGet(t, base+"/api/v1/client/package?os=linux-amd64", ""); c != 401 {
		t.Fatalf("package unauthenticated: %d", c)
	}

	// 生成配对码 → 兑换成设备令牌 → 用令牌访问 /me
	code, pr, _ := doJSON(t, "POST", base+"/api/v1/client/pair", tok, map[string]any{"server": "https://drive.example.com"})
	if code != 201 {
		t.Fatalf("pair: %d %v", code, pr)
	}
	pc := pr["code"].(string)
	if !strings.HasPrefix(pr["deep_link"].(string), "fasteda://pair?server=https%3A%2F%2Fdrive.example.com&code=") {
		t.Fatalf("deep link: %v", pr["deep_link"])
	}
	code, rd, _ := doJSON(t, "POST", base+"/api/v1/client/pair/redeem", "", map[string]any{"code": strings.ToLower(pc), "device_name": "办公室PC"})
	if code != 200 || rd["token"] == "" {
		t.Fatalf("redeem: %d %v", code, rd)
	}
	dev := rd["token"].(string)
	if c, me, _ := doJSON(t, "GET", base+"/api/v1/me", dev, nil); c != 200 || me["email"] != cfg.AdminEmail {
		t.Fatalf("device token must authenticate as the pairing user: %d %v", c, me)
	}
	// 一次性：再用同一个码失败；乱码失败
	if c, _, _ := doJSON(t, "POST", base+"/api/v1/client/pair/redeem", "", map[string]any{"code": pc}); c != 400 {
		t.Fatalf("code reuse: %d", c)
	}
	if c, _, _ := doJSON(t, "POST", base+"/api/v1/client/pair/redeem", "", map[string]any{"code": "AAAA-BBBB-CCCC"}); c != 400 {
		t.Fatalf("bad code: %d", c)
	}

	// 设备列表 → 撤销后令牌失效
	code, dl, _ := doJSON(t, "GET", base+"/api/v1/client/devices", tok, nil)
	items := dl["items"].([]any)
	if code != 200 || len(items) != 1 || !strings.Contains(items[0].(map[string]any)["name"].(string), "办公室PC") {
		t.Fatalf("devices: %d %v", code, dl)
	}
	id := items[0].(map[string]any)["id"].(string)
	if c, _, _ := doJSON(t, "DELETE", base+"/api/v1/api-tokens/"+id, tok, nil); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	if c, _, _ := doJSON(t, "GET", base+"/api/v1/me", dev, nil); c != 401 {
		t.Fatalf("revoked device token must fail: %d", c)
	}

	// 预配置压缩包：Linux 为 tar.gz，Windows 为 zip，都带 fasteda-pair.json，且其中的码可用
	c, body, _ := rawGet(t, base+"/api/v1/client/package?os=linux-amd64&server=https://drive.example.com", tok)
	if c != 200 {
		t.Fatalf("package: %d", c)
	}
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	files := map[string][]byte{}
	modes := map[string]int64{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		b, _ := io.ReadAll(tr)
		files[strings.TrimPrefix(h.Name, "fasteda-drive-client/")] = b
		modes[strings.TrimPrefix(h.Name, "fasteda-drive-client/")] = h.Mode
	}
	if !strings.Contains(string(files["fasteda-tray"]), "fake-linux") || modes["fasteda-tray"]&0o111 == 0 || files["install.sh"] == nil {
		t.Fatalf("package contents: %v", files)
	}
	var pf struct{ Server, Code string }
	_ = json.Unmarshal(files["fasteda-pair.json"], &pf)
	if pf.Server != "https://drive.example.com" || pf.Code == "" {
		t.Fatalf("pair file: %s", files["fasteda-pair.json"])
	}
	if code, rd2, _ := doJSON(t, "POST", base+"/api/v1/client/pair/redeem", "", map[string]any{"code": pf.Code}); code != 200 || rd2["token"] == "" {
		t.Fatalf("code embedded in package must be redeemable: %d %v", code, rd2)
	}
	c, zbody, _ := rawGet(t, base+"/api/v1/client/package?os=windows-amd64", tok)
	zr, err := zip.NewReader(bytes.NewReader(zbody), int64(len(zbody)))
	if c != 200 || err != nil {
		t.Fatalf("zip package: %d %v", c, err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["fasteda-tray.exe"] || !names["fasteda-pair.json"] {
		t.Fatalf("zip files: %v", names)
	}
	if c, _, _ := rawGet(t, base+"/api/v1/client/package?os=linux-arm64", tok); c != 404 {
		t.Fatalf("unbuilt platform: %d", c)
	}

	// 一键安装脚本：公开，注入配对码但拒绝危险字符
	_, sh, _ := rawGet(t, base+"/api/v1/client/install.sh?code=ABCD-EFGH-JKLM", "")
	if !strings.Contains(string(sh), `CODE="ABCD-EFGH-JKLM"`) || !strings.Contains(string(sh), "/downloads/fasteda-tray-linux-") {
		t.Fatalf("install.sh: %s", sh)
	}
	_, sh2, _ := rawGet(t, base+"/api/v1/client/install.sh?code=%22%3B+rm+-rf+%2F", "")
	if !strings.Contains(string(sh2), `CODE=""`) {
		t.Fatalf("unsafe code must be dropped: %s", sh2)
	}
}
