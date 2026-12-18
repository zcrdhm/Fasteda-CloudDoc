package server

// 内置文本编辑器（txt / md / json / csv / 源码 / 配置 …）。
//
//	GET /api/v1/nodes/{id}/text[?enc=<编码>]   读取（自动识别编码与换行）
//	PUT /api/v1/nodes/{id}/text?base=&force=&enc=&eol=   保存（body 为 UTF-8 文本）
//
// 浏览器只处理 UTF-8；GBK / Big5 / UTF-16 / BOM / CRLF 等由服务端转换并在保存时还原，
// 避免“一保存就把中文文件改成乱码、把 Windows 换行改成 Unix 换行”。

import (
	"bytes"
	_ "embed"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"

	"github.com/fasteda/drive/internal/filetype"
)

//go:embed text_editor_page.html
var textEditorPageHTML []byte

const (
	textEditMaxBytes = 5 << 20 // 5MB：超过则不在线编辑
	textSniffBytes   = 8000
)

// 支持的编码名（API 参数 / 页面下拉）。
var textEncodings = []string{"utf-8", "utf-8-bom", "gb18030", "big5", "utf-16le", "utf-16be", "windows-1252"}

func (a *App) handleBuiltinEditorPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(textEditorPageHTML)
}

func validEncName(s string) bool {
	for _, e := range textEncodings {
		if e == s {
			return true
		}
	}
	return false
}

// decodeText 返回 UTF-8 文本、实际使用的编码名、是否有无法解码的字节（lossy）。
// force 非空时按指定编码解码。
func decodeText(raw []byte, force string) (text string, enc string, lossy bool) {
	enc = force
	if enc == "" {
		switch {
		case bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}):
			enc = "utf-8-bom"
		case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}):
			enc = "utf-16le"
		case bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
			enc = "utf-16be"
		case utf8.Valid(raw):
			enc = "utf-8"
		default:
			// 非法 UTF-8：优先按 GB18030（国内最常见），不行再试 Big5。
			if t, bad := decodeWith(raw, simplifiedchinese.GB18030); !bad {
				return t, "gb18030", false
			}
			if t, bad := decodeWith(raw, traditionalchinese.Big5); !bad {
				return t, "big5", false
			}
			t, _ := decodeWith(raw, charmap.Windows1252)
			return t, "windows-1252", true
		}
	}
	switch enc {
	case "utf-8":
		if utf8.Valid(raw) {
			return string(raw), enc, false
		}
		return strings.ToValidUTF8(string(raw), "\uFFFD"), enc, true
	case "utf-8-bom":
		raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
		if utf8.Valid(raw) {
			return string(raw), enc, false
		}
		return strings.ToValidUTF8(string(raw), "\uFFFD"), enc, true
	case "utf-16le":
		raw = bytes.TrimPrefix(raw, []byte{0xFF, 0xFE})
		t, bad := decodeWith(raw, unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM))
		return t, enc, bad
	case "utf-16be":
		raw = bytes.TrimPrefix(raw, []byte{0xFE, 0xFF})
		t, bad := decodeWith(raw, unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM))
		return t, enc, bad
	case "gb18030":
		t, bad := decodeWith(raw, simplifiedchinese.GB18030)
		return t, enc, bad
	case "big5":
		t, bad := decodeWith(raw, traditionalchinese.Big5)
		return t, enc, bad
	case "windows-1252":
		t, bad := decodeWith(raw, charmap.Windows1252)
		return t, enc, bad
	}
	return string(raw), "utf-8", !utf8.Valid(raw)
}

func decodeWith(raw []byte, e encoding.Encoding) (string, bool) {
	out, _, err := transform.Bytes(e.NewDecoder(), raw)
	if err != nil {
		return string(out), true
	}
	s := string(out)
	return s, strings.ContainsRune(s, '\uFFFD')
}

// encodeText 把 UTF-8 文本按 enc 编码（含 BOM 处理）。
func encodeText(text string, enc string) ([]byte, error) {
	switch enc {
	case "", "utf-8":
		return []byte(text), nil
	case "utf-8-bom":
		return append([]byte{0xEF, 0xBB, 0xBF}, text...), nil
	case "utf-16le":
		out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(text))
		return out, err
	case "utf-16be":
		// UseBOM 在大端编码时也写入 BOM（FE FF）。
		out, err := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(text))
		return out, err
	case "gb18030":
		return simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(text))
	case "big5":
		return traditionalchinese.Big5.NewEncoder().Bytes([]byte(text))
	case "windows-1252":
		return charmap.Windows1252.NewEncoder().Bytes([]byte(text))
	}
	return []byte(text), nil
}

// detectEOL 统计占多数的换行风格：lf / crlf / cr。
func detectEOL(s string) string {
	crlf := strings.Count(s, "\r\n")
	lf := strings.Count(s, "\n") - crlf
	cr := strings.Count(s, "\r") - crlf
	switch {
	case crlf >= lf && crlf >= cr && crlf > 0:
		return "crlf"
	case cr > lf && cr > crlf:
		return "cr"
	}
	return "lf"
}

func normalizeEOL(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func applyEOL(s, eol string) string {
	s = normalizeEOL(s)
	switch eol {
	case "crlf":
		return strings.ReplaceAll(s, "\n", "\r\n")
	case "cr":
		return strings.ReplaceAll(s, "\n", "\r")
	}
	return s
}

// looksBinaryText：含 NUL 字节（且不是 UTF-16 文本）视为二进制。
func looksBinaryText(raw []byte) bool {
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		return false
	}
	n := len(raw)
	if n > textSniffBytes {
		n = textSniffBytes
	}
	return bytes.IndexByte(raw[:n], 0) >= 0
}

// handleTextGet：GET /api/v1/nodes/{id}/text
func (a *App) handleTextGet(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	share := a.shareCtx(c)
	perm, allowDL, err := a.effectivePerm(c.TenantID, c.UserID, id, share)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var hash, name, curRev, typ string
	var size int64
	if err := a.Store.DB.QueryRow(`SELECT content_hash,name,COALESCE(current_revision_id,''),size,type FROM nodes WHERE id=? AND tenant_id=? AND status='active'`,
		id, c.TenantID).Scan(&hash, &name, &curRev, &size, &typ); err != nil || typ != "file" {
		writeErr(w, 404, "not found")
		return
	}
	if !filetype.CanBuiltinEdit(name) {
		writeErr(w, 415, "not a text file")
		return
	}
	canEdit := perm.Allows(PermEdit) && (share == nil || parsePerm(share.Permission).Allows(PermEdit))
	var displayName string
	_ = a.Store.DB.QueryRow(`SELECT display_name FROM users WHERE id=?`, c.UserID).Scan(&displayName)
	if displayName == "" {
		displayName = c.Email
	}
	dl := ""
	if allowDL && hash != "" {
		dl = a.signBlobURL(hash, name, 10*time.Minute)
	}
	wm := a.watermarkForNode(c.TenantID, c.UserID, id)
	var wmOut any
	if wm.Enabled {
		wmOut = wm
	}
	base := map[string]any{
		"id": id, "name": name, "lang": filetype.Lang(name), "revision_id": curRev, "size": size,
		"can_edit": canEdit, "allow_download": allowDL, "download_url": dl, "user_name": displayName,
		"watermark": wmOut, "max_bytes": textEditMaxBytes, "encodings": textEncodings,
	}
	a.touchAccess(c.UserID, id)
	if size > textEditMaxBytes {
		base["error"] = "too_large"
		base["message"] = "文件超过 5MB，不能在线编辑。"
		writeJSON(w, 413, base)
		return
	}
	var raw []byte
	if hash != "" {
		p, perr := a.Store.SafeBlobPath(hash)
		if perr == nil {
			raw, err = os.ReadFile(p)
		} else {
			err = perr
		}
		if err != nil {
			writeErr(w, 500, "read failed")
			return
		}
	}
	if looksBinaryText(raw) {
		base["error"] = "binary"
		base["message"] = "这个文件包含二进制内容，不能当作文本打开。"
		writeJSON(w, 415, base)
		return
	}
	force := strings.ToLower(r.URL.Query().Get("enc"))
	if force != "" && !validEncName(force) {
		writeErr(w, 400, "unsupported encoding")
		return
	}
	text, enc, lossy := decodeText(raw, force)
	base["encoding"] = enc
	base["lossy"] = lossy
	base["eol"] = detectEOL(text)
	base["text"] = normalizeEOL(text)
	writeJSON(w, 200, base)
}

// handleTextPut：PUT /api/v1/nodes/{id}/text
func (a *App) handleTextPut(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	share := a.shareCtx(c)
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, share)
	if err != nil || !perm.Allows(PermEdit) || (share != nil && !parsePerm(share.Permission).Allows(PermEdit)) {
		writeErr(w, 403, "forbidden")
		return
	}
	var name, curRev, typ string
	if err := a.Store.DB.QueryRow(`SELECT name,COALESCE(current_revision_id,''),type FROM nodes WHERE id=? AND tenant_id=? AND status='active'`,
		id, c.TenantID).Scan(&name, &curRev, &typ); err != nil || typ != "file" {
		writeErr(w, 404, "not found")
		return
	}
	if !filetype.CanBuiltinEdit(name) {
		writeErr(w, 415, "not a text file")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, textEditMaxBytes*2+1))
	if err != nil {
		writeErr(w, 400, "read body failed")
		return
	}
	if len(body) > textEditMaxBytes*2 {
		writeErr(w, 413, "file too large")
		return
	}
	if !utf8.Valid(body) {
		writeErr(w, 400, "body must be utf-8")
		return
	}
	q := r.URL.Query()
	enc := strings.ToLower(q.Get("enc"))
	if enc == "" {
		enc = "utf-8"
	}
	if !validEncName(enc) {
		writeErr(w, 400, "unsupported encoding")
		return
	}
	eol := strings.ToLower(q.Get("eol"))
	if eol != "" && eol != "lf" && eol != "crlf" && eol != "cr" {
		writeErr(w, 400, "bad eol")
		return
	}
	if base := q.Get("base"); base != "" && q.Get("force") != "1" && curRev != "" && base != curRev {
		writeJSON(w, 409, map[string]any{"error": "conflict", "message": "文件在你编辑期间已被其他人更新", "current_revision_id": curRev})
		return
	}
	text := applyEOL(string(body), eol)
	data, err := encodeText(text, enc)
	if err != nil {
		writeJSON(w, 422, map[string]any{"error": "unencodable", "message": "内容含有无法用 " + enc + " 表示的字符，请改用 UTF-8 保存。"})
		return
	}
	if len(data) > textEditMaxBytes { // 与读取上限一致：超过 5MB 的文件不允许保存（否则下次打不开）
		writeErr(w, 413, "file too large")
		return
	}
	// 自动保存（source=text-autosave）只与 10 分钟内同一人的自动保存版本合并；
	// 手动保存（source=text-editor）总是新建版本，不会覆盖用户保存过的历史版本。
	source, coalesce := "text-editor", time.Duration(0)
	if r.URL.Query().Get("auto") == "1" {
		source, coalesce = "text-autosave", 10*time.Minute
	}
	rev, err := a.commitNodeRevisionOpts(c.UserID, id, data, "text save", source, coalesce)
	if err != nil {
		a.writeOfficeSaveErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "name": name, "revision_id": rev, "size": len(data)})
}
