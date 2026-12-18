package server

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/clientver"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

// 同步客户端（fasteda-tray）的分发与「网页 ↔ 客户端」联动：
//   - /downloads/{file}            公开下载二进制（文件放在 <DataDir>/clients/）
//   - /api/v1/client/info          公开：版本、可用平台
//   - /api/v1/client/pair          登录用户：生成一次性配对码（网页「连接客户端」/ 下载包内置）
//   - /api/v1/client/pair/redeem   公开：客户端用配对码换取设备令牌（免输入账号密码）
//   - /api/v1/client/package       登录用户：下载「客户端 + 预配置文件」压缩包，首次运行自动登录
//   - /api/v1/client/install.sh    公开：Linux 一键安装脚本
//   - /api/v1/client/devices       登录用户：已连接的设备（可撤销）

type clientPlatform struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	File  string `json:"file"`
	Arch  string `json:"arch"`
	OS    string `json:"os"`
}

var clientPlatforms = []clientPlatform{
	{"linux-amd64", "Linux · x86_64", "fasteda-tray-linux-amd64", "amd64", "linux"},
	{"linux-arm64", "Linux · ARM64", "fasteda-tray-linux-arm64", "arm64", "linux"},
	{"windows-amd64", "Windows · 64 位", "fasteda-tray-windows-amd64.exe", "amd64", "windows"},
}

func (a *App) clientDirs() []string {
	dirs := []string{filepath.Join(a.Cfg.DataDir, "clients")}
	if v := os.Getenv("FASTEDA_CLIENT_DIR"); v != "" {
		dirs = append([]string{v}, dirs...)
	}
	return dirs
}

func (a *App) clientFile(name string) (string, os.FileInfo) {
	for _, d := range a.clientDirs() {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, st
		}
	}
	return "", nil
}

func findPlatform(id string) (clientPlatform, bool) {
	for _, p := range clientPlatforms {
		if p.ID == id {
			return p, true
		}
	}
	return clientPlatform{}, false
}

// requestOrigin 浏览器 / 客户端访问本服务所用的地址（优先反代头）。
func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host = strings.TrimSpace(strings.Split(h, ",")[0])
	}
	return scheme + "://" + host
}

var safeHost = regexp.MustCompile(`^[A-Za-z0-9.\-_:\[\]]+$`)

func sanitizeOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !safeHost.MatchString(u.Host) {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (a *App) handleClientInfo(w http.ResponseWriter, r *http.Request) {
	type plat struct {
		clientPlatform
		Available bool   `json:"available"`
		Size      int64  `json:"size"`
		URL       string `json:"url"`
	}
	var out []plat
	for _, p := range clientPlatforms {
		_, st := a.clientFile(p.File)
		e := plat{clientPlatform: p, URL: "/downloads/" + p.File}
		if st != nil {
			e.Available, e.Size = true, st.Size()
		}
		out = append(out, e)
	}
	writeJSON(w, 200, map[string]any{"version": clientver.Version, "platforms": out, "origin": requestOrigin(r)})
}

func (a *App) handleClientDownload(w http.ResponseWriter, r *http.Request) {
	name := chiURLParam(r, "file")
	ok := false
	for _, p := range clientPlatforms {
		if p.File == name {
			ok = true
		}
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	path, st := a.clientFile(name)
	if st == nil {
		writeErr(w, 404, "该平台的客户端尚未构建（在服务器上执行 make build-tray-all）")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, 500, "open failed")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(w, r, name, st.ModTime(), f)
}

const pairAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 去掉易混淆字符

func newPairCode() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	var sb strings.Builder
	for i, x := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(pairAlphabet[int(x)%len(pairAlphabet)])
	}
	return sb.String()
}

func normPairCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	return strings.NewReplacer(" ", "", "-", "").Replace(s)
}

func pairHash(code string) string { return authutil.SHA256Hex("pair:" + normPairCode(code)) }

// createPairing 生成一次性配对码，ttl 内有效。
func (a *App) createPairing(c *authutil.Claims, ttl time.Duration) (code string, exp time.Time, err error) {
	code = newPairCode()
	exp = time.Now().UTC().Add(ttl)
	_, err = a.Store.DB.Exec(`INSERT INTO client_pairings(id,tenant_id,user_id,code_hash,created_at,expires_at) VALUES(?,?,?,?,?,?)`,
		uuid.NewString(), c.TenantID, c.UserID, pairHash(code), store.Now(), exp.Format(time.RFC3339Nano))
	return
}

func (a *App) handleClientPair(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if c.ShareMode {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		Server string `json:"server"`
	}
	_ = readJSON(r, &req)
	code, exp, err := a.createPairing(c, 30*time.Minute)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	server := sanitizeOrigin(req.Server)
	if server == "" {
		server = requestOrigin(r)
	}
	link := "fasteda://pair?server=" + url.QueryEscape(server) + "&code=" + url.QueryEscape(code)
	writeJSON(w, 201, map[string]any{
		"code": code, "expires_at": exp.Format(time.RFC3339), "server": server, "deep_link": link,
		"install_cmd": fmt.Sprintf("curl -fsSL '%s/api/v1/client/install.sh?code=%s' | bash", server, code),
	})
}

func (a *App) handleClientPairRedeem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code       string `json:"code"`
		DeviceName string `json:"device_name"`
		OS         string `json:"os"`
	}
	if err := readJSON(r, &req); err != nil || normPairCode(req.Code) == "" {
		writeErr(w, 400, "code required")
		return
	}
	ipKey := "pair:" + clientIP(r)
	if !a.loginLimiter.allow(ipKey) {
		writeErr(w, 429, "too many attempts")
		return
	}
	h := pairHash(req.Code)
	now := time.Now().UTC()
	// 先在 Go 里判断有效期（RFC3339Nano 字符串不能直接按字典序比较），再用条件 UPDATE 原子领用
	var pid, expStr string
	var usedAt *string
	if err := a.Store.DB.QueryRow(`SELECT id,expires_at,used_at FROM client_pairings WHERE code_hash=?`, h).Scan(&pid, &expStr, &usedAt); err != nil || usedAt != nil || isSessionExpired(expStr) {
		a.loginLimiter.recordFailure(ipKey)
		writeErr(w, 400, "配对码无效、已使用或已过期，请回到网页重新生成")
		return
	}
	res, err := a.Store.DB.Exec(`UPDATE client_pairings SET used_at=?, device_name=? WHERE id=? AND used_at IS NULL`, now.Format(time.RFC3339Nano), req.DeviceName, pid)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, 400, "配对码无效、已使用或已过期，请回到网页重新生成")
		return
	}
	var tenantID, userID, email, display string
	if err := a.Store.DB.QueryRow(`SELECT p.tenant_id,u.id,u.email,u.display_name FROM client_pairings p JOIN users u ON u.id=p.user_id WHERE p.code_hash=? AND COALESCE(u.disabled,0)=0`, h).
		Scan(&tenantID, &userID, &email, &display); err != nil {
		writeErr(w, 400, "账号不可用")
		return
	}
	name := strings.TrimSpace(req.DeviceName)
	if name == "" {
		name = "未命名设备"
	}
	if len([]rune(name)) > 60 {
		name = string([]rune(name)[:60])
	}
	name = "同步客户端 · " + name
	raw, _ := authutil.RandomToken(24)
	exp := now.Add(365 * 24 * time.Hour).Format(time.RFC3339Nano)
	if _, err := a.Store.DB.Exec(`INSERT INTO api_tokens(id,tenant_id,user_id,name,token_hash,created_at,revoked,expires_at) VALUES(?,?,?,?,?,?,0,?)`,
		uuid.NewString(), tenantID, userID, name, authutil.SHA256Hex(raw), store.Now(), exp); err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	a.audit(tenantID, userID, "client.pair", "api_token", "", name)
	writeJSON(w, 200, map[string]any{
		"token": raw, "expires_at": exp, "tenant_id": tenantID,
		"user": map[string]any{"id": userID, "email": email, "display_name": display},
	})
}

type pairFile struct {
	Server    string `json:"server"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
	User      string `json:"user"`
}

const installShTemplate = `#!/usr/bin/env bash
# Fasteda Drive 同步客户端 · 一键安装（Linux，当前用户）
set -euo pipefail
SERVER="__SERVER__"
CODE="__CODE__"
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "不支持的 CPU 架构: $(uname -m)" >&2; exit 1 ;;
esac
BIN="$HOME/.local/bin/fasteda-tray"
mkdir -p "$(dirname "$BIN")"
echo "[1/4] 下载客户端 ($ARCH)…"
curl -fSL "$SERVER/downloads/fasteda-tray-linux-$ARCH" -o "$BIN.new"
chmod 0755 "$BIN.new" && mv -f "$BIN.new" "$BIN"
echo "[2/4] 注册开机自启与桌面集成…"
"$BIN" install-autostart || true
"$BIN" install-desktop || true
if [ -n "$CODE" ]; then
  echo "[3/4] 使用配对码自动登录…"
  "$BIN" pair --server "$SERVER" --code "$CODE" || echo "配对失败（配对码可能已过期），请在控制面板中登录。"
else
  echo "[3/4] 跳过自动登录（未提供配对码）"
fi
echo "[4/4] 启动客户端…"
nohup "$BIN" >/dev/null 2>&1 &
echo "完成。控制面板: http://127.0.0.1:18099"
`

var safeCode = regexp.MustCompile(`^[A-Za-z0-9-]*$`)

func (a *App) handleClientInstallSh(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	if !safeCode.MatchString(code) || len(code) > 40 {
		code = ""
	}
	server := requestOrigin(r)
	if !safeHost.MatchString(strings.TrimPrefix(strings.TrimPrefix(server, "https://"), "http://")) {
		writeErr(w, 400, "bad host")
		return
	}
	s := strings.NewReplacer("__SERVER__", server, "__CODE__", code).Replace(installShTemplate)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, s)
}

const readmeLinux = `Fasteda Drive 同步客户端
========================
本压缩包已绑定你的账号（fasteda-pair.json 内含 30 分钟有效的一次性配对码）。

  1. 运行 ./install.sh        # 安装到 ~/.local/bin，注册开机自启，并自动登录
  或直接 ./fasteda-tray       # 首次启动会读取 fasteda-pair.json 自动登录

配对码过期后，请回到网页点击「同步客户端 → 重新下载」。
`

const installShPkg = `#!/usr/bin/env bash
set -euo pipefail
DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN="$HOME/.local/bin/fasteda-tray"
mkdir -p "$(dirname "$BIN")"
install -m 0755 "$DIR/fasteda-tray" "$BIN.new" && mv -f "$BIN.new" "$BIN"
"$BIN" install-autostart || true
"$BIN" install-desktop || true
if [ -f "$DIR/fasteda-pair.json" ]; then
  "$BIN" pair --file "$DIR/fasteda-pair.json" && rm -f "$DIR/fasteda-pair.json" || echo "自动登录失败（配对码可能已过期），请在控制面板中登录。"
fi
nohup "$BIN" >/dev/null 2>&1 &
echo "已安装并启动。控制面板: http://127.0.0.1:18099"
`

const readmeWindows = "Fasteda Drive 同步客户端\r\n========================\r\n本压缩包已绑定你的账号。直接双击 fasteda-tray.exe：首次启动会读取同目录下的 fasteda-pair.json 自动登录\r\n（配对码 30 分钟内有效，过期请回到网页重新下载）。\r\n登录后可在托盘菜单或控制面板中启用「开机自启」。\r\n"

func (a *App) handleClientPackage(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if c.ShareMode {
		writeErr(w, 403, "forbidden")
		return
	}
	pf, ok := findPlatform(r.URL.Query().Get("os"))
	if !ok {
		writeErr(w, 400, "unknown platform")
		return
	}
	path, st := a.clientFile(pf.File)
	if st == nil {
		writeErr(w, 404, "该平台的客户端尚未构建（在服务器上执行 make build-tray-all）")
		return
	}
	bin, err := os.ReadFile(path)
	if err != nil {
		writeErr(w, 500, "read failed")
		return
	}
	code, exp, err := a.createPairing(c, 30*time.Minute)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	server := sanitizeOrigin(r.URL.Query().Get("server"))
	if server == "" {
		server = requestOrigin(r)
	}
	meta, _ := json.MarshalIndent(pairFile{Server: server, Code: code, ExpiresAt: exp.Format(time.RFC3339), User: c.Email}, "", "  ")
	a.audit(c.TenantID, c.UserID, "client.package", "client", pf.ID, "")
	w.Header().Set("Cache-Control", "no-store")
	if pf.OS == "windows" {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="fasteda-drive-client-`+pf.ID+`.zip"`)
		zw := zip.NewWriter(w)
		add := func(name string, data []byte, mode os.FileMode) {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate}
			h.SetMode(mode)
			h.Modified = time.Now()
			fw, _ := zw.CreateHeader(h)
			_, _ = fw.Write(data)
		}
		add("fasteda-tray.exe", bin, 0o755)
		add("fasteda-pair.json", meta, 0o600)
		add("README.txt", []byte(readmeWindows), 0o644)
		_ = zw.Close()
		return
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, data []byte, mode int64) {
		_ = tw.WriteHeader(&tar.Header{Name: "fasteda-drive-client/" + name, Mode: mode, Size: int64(len(data)), ModTime: time.Now()})
		_, _ = tw.Write(data)
	}
	add("fasteda-tray", bin, 0o755)
	add("fasteda-pair.json", meta, 0o600)
	add("install.sh", []byte(installShPkg), 0o755)
	add("README.txt", []byte(readmeLinux), 0o644)
	_ = tw.Close()
	_ = gz.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="fasteda-drive-client-`+pf.ID+`.tar.gz"`)
	_, _ = w.Write(buf.Bytes())
}

// handleClientDevices 列出当前用户通过配对 / 登录创建的客户端设备令牌。
func (a *App) handleClientDevices(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`SELECT id,name,created_at,COALESCE(expires_at,'') FROM api_tokens
		WHERE user_id=? AND tenant_id=? AND revoked=0 AND (name LIKE '同步客户端 · %' OR name LIKE 'Fasteda Tray (%')
		ORDER BY created_at DESC`, c.UserID, c.TenantID)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, created, exp string
		_ = rows.Scan(&id, &name, &created, &exp)
		if exp != "" && isSessionExpired(exp) {
			continue
		}
		items = append(items, map[string]any{
			"id": id, "name": strings.TrimPrefix(strings.TrimPrefix(name, "同步客户端 · "), "Fasteda Tray "),
			"created_at": created, "expires_at": exp,
		})
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
