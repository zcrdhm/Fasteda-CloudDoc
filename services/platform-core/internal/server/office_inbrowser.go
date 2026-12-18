package server

// 内置 Office 编辑（无需 Document Server / Docker）。
//
// 编辑器内核（OnlyOffice web-apps + sdkjs + x2t WebAssembly 转换器）作为静态资源随项目分发，
// 全部在用户浏览器内运行：浏览器下载 docx/xlsx/pptx → x2t(wasm) 转成编辑器内部格式 → 编辑 →
// 保存时再转回 docx/xlsx/pptx，通过 PUT /api/v1/nodes/{id}/office/content 写入新版本。
// 服务端只做三件事：托管静态资源、鉴权、落盘版本。

import (
	"bytes"
	_ "embed"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

//go:embed office_wasm_page.html
var officeWasmPageHTML []byte

//go:embed templates/blank.docx
var blankDocx []byte

//go:embed templates/blank.xlsx
var blankXlsx []byte

//go:embed templates/blank.pptx
var blankPptx []byte

// 内置编辑器可以直接打开的格式。xls/ppt 能读入但 x2t(wasm) 无法写回，保存时另存为对应的 OOXML。
// 注意：当前随附的 x2t(wasm) 构建不支持读取 .doc / .odt / .rtf，这些格式不在此列。
var wasmOfficeExts = map[string]bool{
	"docx": true,
	"xlsx": true, "xls": true, "ods": true,
	"pptx": true, "ppt": true, "odp": true,
}

// x2t 不能写出的旧格式 → 保存时转成的新格式。
var wasmLegacySaveAs = map[string]string{"xls": "xlsx", "ppt": "pptx"}

const officeSaveMaxBytes = 256 << 20

// officeRuntimeDir 返回内置 Office 运行时所在目录；未安装时返回空串。
func (a *App) officeRuntimeDir() string {
	cands := []string{os.Getenv("FASTEDA_OFFICE_RUNTIME_DIR")}
	cands = append(cands,
		filepath.Join(a.Cfg.DataDir, "office-runtime"),
		filepath.Join("apps", "office-runtime"),
		filepath.Join("..", "..", "apps", "office-runtime"),
		filepath.Join(filepath.Dir(a.Cfg.DataDir), "apps", "office-runtime"),
	)
	for _, c := range cands {
		if c == "" {
			continue
		}
		if st, err := os.Stat(filepath.Join(c, "web-apps", "apps", "api", "documents", "api.js")); err != nil || st.IsDir() {
			continue
		}
		if st, err := os.Stat(filepath.Join(c, "wasm", "x2t", "x2t.wasm")); err != nil || st.IsDir() {
			continue
		}
		return c
	}
	return ""
}

var runtimeMime = map[string]string{
	".js": "application/javascript; charset=utf-8", ".mjs": "application/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".html": "text/html; charset=utf-8", ".json": "application/json",
	".wasm": "application/wasm", ".svg": "image/svg+xml", ".png": "image/png", ".gif": "image/gif",
	".jpg": "image/jpeg", ".ico": "image/x-icon", ".woff": "font/woff", ".woff2": "font/woff2",
	".ttf": "font/ttf", ".otf": "font/otf", ".xml": "application/xml", ".txt": "text/plain; charset=utf-8",
	".map": "application/json",
}

// handleOfficeRuntime 托管 /office-runtime/*：只读静态资源，带预压缩(.gz)支持。
func (a *App) handleOfficeRuntime(w http.ResponseWriter, r *http.Request) {
	root := a.officeRuntimeDir()
	if root == "" {
		http.NotFound(w, r)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, "/office-runtime/")
	rel = filepath.Clean("/" + rel)
	if rel == "/" || strings.Contains(rel, "..") {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(root, rel)
	st, err := os.Stat(full)
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(rel))
	ctype := runtimeMime[ext]
	if ctype == "" {
		ctype = mime.TypeByExtension(ext)
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("Vary", "Accept-Encoding")
	src := full
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		if gst, err := os.Stat(full + ".gz"); err == nil && !gst.IsDir() && !gst.ModTime().Before(st.ModTime().Add(-time.Hour)) {
			src = full + ".gz"
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	f, err := os.Open(src)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	fst, _ := f.Stat()
	http.ServeContent(w, r, filepath.Base(full), fst.ModTime(), f)
}

// handleWasmOfficeEditorPage 返回编辑器宿主页（静态 HTML，节点 ID 由页面从 URL 读取）。
func (a *App) handleWasmOfficeEditorPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(officeWasmPageHTML)
}

var (
	errOfficeQuota    = errors.New("quota exceeded")
	errOfficeStorage  = errors.New("storage error")
	errOfficeNotFound = errors.New("not found")
)

// commitNodeRevision 把 data 写成 nodeID 的新版本（配额检查、blob、revision、node 更新、审计）。
func (a *App) commitNodeRevision(userID, nodeID string, data []byte, message, source string) (revID string, err error) {
	return a.commitNodeRevisionOpts(userID, nodeID, data, message, source, 0)
}

// commitNodeRevisionOpts 与 commitNodeRevision 相同；coalesce>0 时，若该文件最新一条版本是同一用户、
// 同一来源、且创建于 coalesce 时间窗口内，则原地更新该版本而不新增版本（用于自动保存，避免版本爆炸）。
func (a *App) commitNodeRevisionOpts(userID, nodeID string, data []byte, message, source string, coalesce time.Duration) (revID string, err error) {
	var tenantID, wsID string
	var oldSize int64
	if err := a.Store.DB.QueryRow(`SELECT tenant_id,workspace_id,size FROM nodes WHERE id=? AND status='active'`, nodeID).Scan(&tenantID, &wsID, &oldSize); err != nil {
		return "", errOfficeNotFound
	}
	delta := int64(len(data)) - oldSize
	if delta > 0 && wsID != "" {
		var limit, used, reserved int64
		if err := a.Store.DB.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=?`, wsID).Scan(&limit, &used, &reserved); err == nil {
			if used+reserved+delta > limit {
				return "", errOfficeQuota
			}
		}
	}
	hash := authutil.HashBytes(data)
	if err := a.Store.WriteBlob(a.Store.WorkspaceStorage(wsID), hash, data); err != nil {
		log.Printf("storage write failed: %v", err)
		return "", errOfficeStorage
	}
	var maxVer int
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(MAX(version_no),0) FROM revisions WHERE node_id=?`, nodeID).Scan(&maxVer)
	revID = uuid.NewString()
	now := store.Now()
	tx, err := a.Store.DB.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	merged := false
	if coalesce > 0 {
		var lastID, lastEditor, lastSource, lastAt string
		if qerr := tx.QueryRow(`SELECT id,COALESCE(editor_id,''),COALESCE(source,''),created_at FROM revisions WHERE node_id=? ORDER BY version_no DESC LIMIT 1`,
			nodeID).Scan(&lastID, &lastEditor, &lastSource, &lastAt); qerr == nil && lastEditor == userID && lastSource == source {
			if t, perr := time.Parse(time.RFC3339Nano, lastAt); perr == nil && time.Since(t) < coalesce {
				if _, err = tx.Exec(`UPDATE revisions SET blob_key=?, message=? WHERE id=?`, hash, message, lastID); err != nil {
					return "", err
				}
				revID = lastID
				merged = true
			}
		}
	}
	if !merged {
		if _, err = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
			VALUES(?,?,?,?,?,?,?,?,?)`, revID, tenantID, nodeID, hash, maxVer+1, userID, message, source, now); err != nil {
			return "", err
		}
	}
	if _, err = tx.Exec(`UPDATE nodes SET current_revision_id=?, content_hash=?, size=?, updated_at=?, updated_by=? WHERE id=?`,
		revID, hash, len(data), now, userID, nodeID); err != nil {
		return "", err
	}
	if wsID != "" && delta != 0 {
		_, _ = tx.Exec(`UPDATE quotas SET used_bytes=MAX(0, used_bytes+?) WHERE workspace_id=? AND tenant_id=?`, delta, wsID, tenantID)
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	a.audit(tenantID, userID, "office.save", "node", nodeID, revID)
	return revID, nil
}

// createFileUnder 在 parentID 下新建文件节点（同名自动加后缀）。
func (a *App) createFileUnder(c *authutil.Claims, parentID, name string, data []byte, source string) (nodeID, finalName, revID string, err error) {
	var wsID string
	_ = a.Store.DB.QueryRow(`SELECT workspace_id FROM nodes WHERE id=?`, parentID).Scan(&wsID)
	finalName = a.uniqueChildName(parentID, name)
	hash, err := a.putBlobBytes(wsID, data)
	if err != nil {
		return "", "", "", err
	}
	if wsID != "" {
		var limit, used, reserved int64
		if qerr := a.Store.DB.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=?`, wsID).Scan(&limit, &used, &reserved); qerr == nil {
			if used+reserved+int64(len(data)) > limit {
				return "", "", "", errOfficeQuota
			}
		}
	}
	nodeID, revID = uuid.NewString(), uuid.NewString()
	now := store.Now()
	tx, err := a.Store.DB.Begin()
	if err != nil {
		return "", "", "", err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,content_hash,current_revision_id,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,?,?,'file','active',?,?,?,1,?,?,?,?)`,
		nodeID, c.TenantID, wsID, parentID, finalName, len(data), hash, revID, c.UserID, c.UserID, now, now); err != nil {
		return "", "", "", err
	}
	if _, err = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, revID, c.TenantID, nodeID, hash, 1, c.UserID, "create", source, now); err != nil {
		return "", "", "", err
	}
	_, _ = tx.Exec(`UPDATE quotas SET used_bytes=used_bytes+? WHERE workspace_id=? AND tenant_id=?`, len(data), wsID, c.TenantID)
	if err = tx.Commit(); err != nil {
		return "", "", "", err
	}
	a.audit(c.TenantID, c.UserID, "file.create", "node", nodeID, finalName)
	return nodeID, finalName, revID, nil
}

func looksLikeZip(b []byte) bool {
	return len(b) > 4 && bytes.Equal(b[:4], []byte("PK\x03\x04"))
}

// handleOfficeContentPut 接收内置编辑器保存的整份文档（原始字节）。
//
//	PUT /api/v1/nodes/{id}/office/content?base=<revision_id>[&force=1][&as=docx|xlsx|pptx]
//
// base：打开时的版本号，若期间被他人保存则返回 409（force=1 覆盖）。
// as：旧格式（doc/xls/ppt）无法原样写回，改为在同目录另存为新格式文件。
func (a *App) handleOfficeContentPut(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	share := a.shareCtx(c)
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, share)
	if err != nil || !perm.Allows(PermEdit) || (share != nil && !parsePerm(share.Permission).Allows(PermEdit)) {
		writeErr(w, 403, "forbidden")
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, officeSaveMaxBytes+1))
	if err != nil {
		writeErr(w, 400, "read body failed")
		return
	}
	if len(data) > officeSaveMaxBytes {
		writeErr(w, 413, "file too large")
		return
	}
	if !looksLikeZip(data) {
		writeErr(w, 400, "invalid office document")
		return
	}
	var name, parentID, curRev string
	var typ string
	if err := a.Store.DB.QueryRow(`SELECT name,COALESCE(parent_id,''),COALESCE(current_revision_id,''),type FROM nodes WHERE id=? AND tenant_id=? AND status='active'`,
		id, c.TenantID).Scan(&name, &parentID, &curRev, &typ); err != nil || typ != "file" {
		writeErr(w, 404, "not found")
		return
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if !wasmOfficeExts[ext] {
		writeErr(w, 415, "unsupported file type")
		return
	}
	q := r.URL.Query()
	if as := strings.ToLower(q.Get("as")); as != "" {
		if wasmLegacySaveAs[ext] != as {
			writeErr(w, 400, "invalid target format")
			return
		}
		if parentID == "" {
			writeErr(w, 400, "no parent folder")
			return
		}
		pperm, _, perr := a.effectivePerm(c.TenantID, c.UserID, parentID, share)
		if perr != nil || !pperm.Allows(PermEdit) {
			writeErr(w, 403, "forbidden")
			return
		}
		base := strings.TrimSuffix(name, filepath.Ext(name))
		nid, nname, rev, cerr := a.createFileUnder(c, parentID, base+"."+as, data, "office-wasm")
		if cerr != nil {
			a.writeOfficeSaveErr(w, cerr)
			return
		}
		a.touchAccess(c.UserID, nid)
		writeJSON(w, 201, map[string]any{"id": nid, "name": nname, "revision_id": rev, "converted": true})
		return
	}
	if base := q.Get("base"); base != "" && q.Get("force") != "1" && curRev != "" && base != curRev {
		writeJSON(w, 409, map[string]any{"error": "conflict", "message": "文件在你编辑期间已被其他人更新", "current_revision_id": curRev})
		return
	}
	rev, err := a.commitNodeRevision(c.UserID, id, data, "office save", "office-wasm")
	if err != nil {
		a.writeOfficeSaveErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "name": name, "revision_id": rev, "size": len(data)})
}

func (a *App) writeOfficeSaveErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errOfficeQuota):
		writeErr(w, 403, "quota exceeded")
	case errors.Is(err, errOfficeNotFound):
		writeErr(w, 404, "not found")
	default:
		log.Printf("office save failed: %v", err)
		writeErr(w, 500, "save failed")
	}
}
