package server

import (
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/filetype"
	"github.com/fasteda/drive/internal/officeoo"
	"github.com/fasteda/drive/internal/store"
	"github.com/fasteda/drive/internal/version"
	"github.com/google/uuid"
)

func (a *App) handleOfficeSession(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	share := a.shareCtx(c)
	perm, allowDL, err := a.effectivePerm(c.TenantID, c.UserID, id, share)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	mode := "view"
	if perm.Allows(PermEdit) && (share == nil || parsePerm(share.Permission).Allows(PermEdit)) {
		mode = "edit"
	}
	var name, hash, displayName, curRev string
	_ = a.Store.DB.QueryRow(`SELECT name,content_hash,COALESCE(current_revision_id,'') FROM nodes WHERE id=?`, id).Scan(&name, &hash, &curRev)
	_ = a.Store.DB.QueryRow(`SELECT display_name FROM users WHERE id=?`, c.UserID).Scan(&displayName)
	if displayName == "" {
		displayName = c.Email
	}
	kind := filetype.KindOf(name)
	dsReady := (a.Cfg.Office.Provider == "onlyoffice" || a.Cfg.Office.Provider == "collabora") && a.documentServerHealthy()
	editorMode := "unsupported"
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	switch {
	case filetype.CanBuiltinEdit(name):
		editorMode = "builtin_text"
	case filetype.NeedsDocumentServer(name):
		if dsReady && (a.Cfg.Office.Provider == "onlyoffice" || a.Cfg.Office.Provider == "collabora") {
			editorMode = "document_server"
		} else if wasmOfficeExts[ext] && a.officeRuntimeDir() != "" {
			editorMode = "wasm_office" // 内置 OnlyOffice(WASM)：浏览器内运行，无需 Document Server
		} else if ext == "xlsx" || ext == "xls" || ext == "csv" {
			editorMode = "web_office" // 极简网格编辑（仅数值，无公式/样式）
		} else {
			editorMode = "office_needs_ds"
		}
	}
	officeMsg := ""
	if editorMode == "office_needs_ds" && (ext == "doc" || ext == "odt") && a.officeRuntimeDir() != "" {
		officeMsg = "内置编辑器暂不支持直接打开 ." + ext + " 文件。请用 Word/WPS 另存为 .docx 后再在线编辑，或先下载原文件。"
	}
	versionKey := uuid.NewString()
	sessID := uuid.NewString()
	_, _ = a.Store.DB.Exec(`INSERT INTO office_edit_sessions(id,node_id,user_id,version_key,permission,expires_at,created_at)
		VALUES(?,?,?,?,?,?,?)`, sessID, id, c.UserID, versionKey, mode, time.Now().Add(2*time.Hour).UTC().Format(time.RFC3339Nano), store.Now())
	dl := ""
	if hash != "" && allowDL { // 禁止下载的文件不提供下载链接
		dl = a.signBlobURL(hash, name, 10*time.Minute)
	}
	basePublic := strings.TrimRight(a.Cfg.PublicURL, "/")
	baseInternal := a.Cfg.ReachableURL()
	out := map[string]any{
		"session_id":   sessID,
		"version_key":  versionKey,
		"mode":         mode,
		"editor_mode":  editorMode,
		"kind":         kind,
		"provider":     a.Cfg.Office.Provider,
		"document_url": "/api/v1/office/files/" + id + "?session=" + sessID,
		"callback_url": "/api/v1/office/callback",
		"editor_url":   "/office-builtin/" + id + "?session=" + sessID,
		"download_url": dl,
		"filename":     name,
		"ds_url":       a.Cfg.Office.DSURL,
		"message": map[string]string{
			"office_needs_ds": "内置 Office 运行时未安装（缺少 apps/office-runtime，请在项目根目录执行 make office-runtime 后重新 make build），也可先下载原文件。",
			"unsupported":     "此文件类型不支持在线编辑。",
			"builtin_text":    "可使用内置文本编辑器。",
			"document_server": "Document Server 在线编辑",
			"web_office":      "简易表格编辑器（仅数值）；安装内置 Office 运行时后可使用完整编辑器。",
			"wasm_office":     "内置 Office 编辑器（浏览器内运行，无需额外服务）",
		}[editorMode],
	}
	if officeMsg != "" {
		out["message"] = officeMsg
	}
	if editorMode == "web_office" {
		out["editor_url"] = "/office-web/" + id + "?session=" + sessID
	}
	if editorMode == "wasm_office" {
		out["editor_url"] = "/office-wasm/" + id
		out["wasm"] = map[string]any{
			"runtime_url": "/office-runtime",
			"revision_id": curRev,
			"save_url":    "/api/v1/nodes/" + id + "/office/content",
			"ext":         ext,
			"save_as":     wasmLegacySaveAs[ext], // 非空：旧格式，保存时另存为该格式
			"can_edit":    mode == "edit",
			"user_name":   displayName,
		}
	}
	if editorMode == "document_server" && a.Cfg.Office.Provider == "onlyoffice" {
		docKey := fmt.Sprintf("%s_%s", id, hash)
		if len(docKey) > 120 {
			docKey = docKey[:120]
		}
		cfg := officeoo.BuildConfig(officeoo.EditorParams{
			Filename:    name,
			DocumentURL: baseInternal + "/api/v1/office/files/" + id + "?session=" + sessID,
			CallbackURL: baseInternal + "/api/v1/office/callback?session_id=" + sessID + "&node_id=" + id + "&version_key=" + versionKey,
			DocumentKey: docKey,
			UserID:      c.UserID,
			UserName:    displayName,
			Mode:        mode,
		})
		token, err := officeoo.SignConfig(a.Cfg.Office.JWTSecret, cfg)
		if err == nil {
			cfg["token"] = token
		}
		out["editor_url"] = "/office/" + id + "?session=" + sessID
		out["onlyoffice"] = map[string]any{
			"script_url": strings.TrimRight(a.Cfg.Office.DSURL, "/") + "/web-apps/apps/api/documents/api.js",
			"config":     cfg,
			"ds_url":     a.Cfg.Office.DSURL,
		}
	}
	if editorMode == "document_server" && a.Cfg.Office.Provider == "collabora" {
		wopiSrc := basePublic + "/wopi/files/" + id
		out["editor_url"] = "/office-collabora/" + id + "?session=" + sessID
		out["collabora"] = map[string]any{
			"ds_url":       a.Cfg.Office.DSURL,
			"wopi_src":     wopiSrc,
			"access_token": sessID,
			"permission":   mode,
			"filename":     name,
		}
	}
	writeJSON(w, 200, out)
}

func isSessionExpired(expiresAt string) bool {
	if expiresAt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, expiresAt)
	if err != nil {
		return true
	}
	return time.Now().UTC().After(t)
}

func (a *App) isAllowedDSURL(rawURL string) bool {
	dsBase := strings.TrimSpace(a.Cfg.Office.DSURL)
	if dsBase == "" {
		return false
	}
	dsU, err1 := url.Parse(dsBase)
	targetU, err2 := url.Parse(rawURL)
	if err1 != nil || err2 != nil || dsU.Host == "" || targetU.Host == "" {
		return false
	}
	if !strings.EqualFold(dsU.Scheme, targetU.Scheme) || !strings.EqualFold(dsU.Host, targetU.Host) {
		return false
	}
	return targetU.Scheme == "http" || targetU.Scheme == "https"
}

func (a *App) handleOfficeFile(w http.ResponseWriter, r *http.Request) {
	id := chiURLParam(r, "id")
	sess := r.URL.Query().Get("session")
	var vk, perm, exp string
	err := a.Store.DB.QueryRow(`SELECT version_key,permission,expires_at FROM office_edit_sessions WHERE id=? AND node_id=?`, sess, id).Scan(&vk, &perm, &exp)
	if err != nil || isSessionExpired(exp) {
		writeErr(w, 403, "bad or expired session")
		return
	}
	_ = vk
	_ = perm
	var hash, name string
	err = a.Store.DB.QueryRow(`SELECT content_hash,name FROM nodes WHERE id=?`, id).Scan(&hash, &name)
	if err != nil || !store.IsValidBlobHash(hash) {
		writeErr(w, 404, "missing")
		return
	}
	p, err := a.Store.SafeBlobPath(hash)
	if err != nil {
		writeErr(w, 404, "missing")
		return
	}
	w.Header().Set("Content-Type", filetype.MimeOf(name))
	w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
	http.ServeFile(w, r, p)
}

func (a *App) handleOfficeCallback(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}

	// OnlyOffice payload uses status + optional url; builtin uses session_id/node_id/content_base64
	sessionID := r.URL.Query().Get("session_id")
	nodeID := r.URL.Query().Get("node_id")
	versionKey := r.URL.Query().Get("version_key")
	if sessionID == "" {
		if v, ok := raw["session_id"].(string); ok {
			sessionID = v
		}
	}
	if nodeID == "" {
		if v, ok := raw["node_id"].(string); ok {
			nodeID = v
		}
	}
	if versionKey == "" {
		if v, ok := raw["version_key"].(string); ok {
			versionKey = v
		}
	}

	status := 0
	switch v := raw["status"].(type) {
	case float64:
		status = int(v)
	case int:
		status = v
	}

	var vk, userID, perm, exp string
	err := a.Store.DB.QueryRow(`SELECT version_key,user_id,permission,expires_at FROM office_edit_sessions WHERE id=? AND node_id=?`, sessionID, nodeID).
		Scan(&vk, &userID, &perm, &exp)
	if err != nil || isSessionExpired(exp) {
		writeErr(w, 403, "session")
		return
	}
	plain, hasPlain := raw["content_base64"].(string)
	saveNeeded := status == 2 || status == 6 || (status == 0 && hasPlain && plain != "")
	if !saveNeeded {
		writeJSON(w, 200, map[string]any{"error": 0})
		return
	}
	if versionKey != "" && versionKey != vk {
		// Builtin editor path expects HTTP 409; OnlyOffice expects error!=0 with 200.
		if _, hasURL := raw["url"].(string); hasURL && raw["url"] != "" {
			writeJSON(w, 200, map[string]any{"error": 1, "message": "stale version_key"})
			return
		}
		writeJSON(w, 409, map[string]any{"error": 1, "message": "stale version_key"})
		return
	}
	if perm != "edit" {
		writeJSON(w, 200, map[string]any{"error": 1, "message": "readonly"})
		return
	}

	var data []byte
	if u, ok := raw["url"].(string); ok && u != "" {
		// Document Server callback: require valid DS JWT and restrict download origin to configured DSURL.
		dsTok := bearer(r)
		if dsTok == "" {
			if t, ok := raw["token"].(string); ok {
				dsTok = t
			}
		}
		if _, verr := officeoo.VerifyToken(a.Cfg.Office.JWTSecret, dsTok); verr != nil {
			writeErr(w, 403, "invalid callback signature")
			return
		}
		if !a.isAllowedDSURL(u) {
			writeErr(w, 403, "disallowed callback url")
			return
		}
		client := &http.Client{
			Timeout: 120 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if !a.isAllowedDSURL(req.URL.String()) {
					return errString("redirect disallowed")
				}
				return nil
			},
		}
		resp, err := client.Get(u)
		if err != nil {
			writeJSON(w, 200, map[string]any{"error": 1, "message": "download failed"})
			return
		}
		defer resp.Body.Close()
		data, err = io.ReadAll(io.LimitReader(resp.Body, 200<<20))
		if err != nil || len(data) == 0 {
			writeJSON(w, 200, map[string]any{"error": 1, "message": "empty download"})
			return
		}
	} else if s, ok := raw["content_base64"].(string); ok && s != "" {
		if enc, _ := raw["encoding"].(string); enc == "base64" {
			decoded, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				writeJSON(w, 200, map[string]any{"error": 1, "message": "bad base64"})
				return
			}
			data = decoded
		} else {
			data = []byte(s)
		}
	} else {
		writeJSON(w, 200, map[string]any{"error": 0})
		return
	}

	hash := authutil.HashBytes(data)
	var tenantID, wsID string
	var oldSize int64
	var maxVer int
	_ = a.Store.DB.QueryRow(`SELECT tenant_id,workspace_id,size FROM nodes WHERE id=?`, nodeID).Scan(&tenantID, &wsID, &oldSize)
	delta := int64(len(data)) - oldSize
	if delta > 0 && wsID != "" {
		var limit, used, reserved int64
		if err := a.Store.DB.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=?`, wsID).Scan(&limit, &used, &reserved); err == nil {
			if used+reserved+delta > limit {
				writeErr(w, 403, "quota exceeded")
				return
			}
		}
	}
	if err := a.Store.WriteBlob(a.Store.WorkspaceStorage(wsID), hash, data); err != nil {
		log.Printf("storage write failed: %v", err)
		writeErr(w, 500, "storage error")
		return
	}
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(MAX(version_no),0) FROM revisions WHERE node_id=?`, nodeID).Scan(&maxVer)
	revID := uuid.NewString()
	now := store.Now()
	tx, _ := a.Store.DB.Begin()
	defer tx.Rollback()
	_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, revID, tenantID, nodeID, hash, maxVer+1, userID, "office save", "office_callback", now)
	_, _ = tx.Exec(`UPDATE nodes SET current_revision_id=?, content_hash=?, size=?, updated_at=?, updated_by=? WHERE id=?`,
		revID, hash, len(data), now, userID, nodeID)
	if wsID != "" && delta != 0 {
		_, _ = tx.Exec(`UPDATE quotas SET used_bytes=MAX(0, used_bytes+?) WHERE workspace_id=? AND tenant_id=?`, delta, wsID, tenantID)
	}
	newKey := uuid.NewString()
	_, _ = tx.Exec(`UPDATE office_edit_sessions SET version_key=? WHERE id=?`, newKey, sessionID)
	_ = tx.Commit()
	a.audit(tenantID, userID, "office.save", "node", nodeID, revID)
	writeJSON(w, 200, map[string]any{"error": 0, "revision_id": revID, "version_key": newKey})
}

func (a *App) documentServerHealthy() bool {
	u := strings.TrimSpace(a.Cfg.Office.DSURL)
	if u == "" {
		return false
	}
	base := strings.TrimRight(u, "/")
	paths := []string{"/healthcheck"}
	if a.Cfg.Office.Provider == "collabora" {
		paths = []string{"/hosting/discovery", "/"}
	}
	client := &http.Client{Timeout: 2 * time.Second}
	for _, p := range paths {
		resp, err := client.Get(base + p)
		if err != nil {
			continue
		}
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 500 {
			return true
		}
	}
	return false
}

func (a *App) handleListConnectors(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`SELECT id,type,host,port,use_tls,bind_dn,base_dn,user_filter,enabled,created_at,
		COALESCE(auto_sync,0),COALESCE(sync_interval_min,60),COALESCE(jit_provision,1),COALESCE(last_sync_at,''),COALESCE(last_sync_summary,''),
		COALESCE(missing_policy,'mark'),(SELECT COUNT(1) FROM directory_bindings b WHERE b.connector_id=directory_connectors.id)
		FROM directory_connectors WHERE tenant_id=? ORDER BY created_at`, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, typ, host, bindDN, base, filter, created, lastSyncAt, lastSyncSummary, missingPolicy string
		var port, tls, en, autoSync, syncInt, jit, accounts int
		_ = rows.Scan(&id, &typ, &host, &port, &tls, &bindDN, &base, &filter, &en, &created, &autoSync, &syncInt, &jit, &lastSyncAt, &lastSyncSummary, &missingPolicy, &accounts)
		items = append(items, map[string]any{
			"id": id, "type": typ, "host": host, "port": port, "use_tls": tls == 1,
			"bind_dn": bindDN, "base_dn": base, "user_filter": filter,
			"enabled": en == 1, "created_at": created,
			"auto_sync": autoSync == 1, "sync_interval_min": syncInt,
			"jit_provision": jit == 1, "last_sync_at": lastSyncAt, "last_sync_summary": lastSyncSummary,
			"missing_policy": missingPolicy, "account_count": accounts,
			"has_bind_password": true, // never return secret; edit may leave blank to keep
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// handlePublicConnectors lists enabled directory connectors for the pre-login
// "企业目录" picker. Only non-sensitive fields are returned: id and a type label.
// Host, bind DN, filters and secrets are never exposed.
func (a *App) handlePublicConnectors(w http.ResponseWriter, r *http.Request) {
	rows, err := a.Store.DB.Query(`SELECT id,type FROM directory_connectors WHERE enabled=1 ORDER BY created_at`)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer rows.Close()
	typeLabel := map[string]string{"windows_ad": "Windows AD", "freeipa": "FreeIPA"}
	items := []map[string]any{}
	for rows.Next() {
		var id, typ string
		if rows.Scan(&id, &typ) != nil {
			continue
		}
		label := typeLabel[typ]
		if label == "" {
			label = typ
		}
		items = append(items, map[string]any{"id": id, "label": label, "short_id": id[:8]})
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) requireTenantAdmin(c *authutil.Claims) bool {
	if c == nil || c.ShareMode {
		return false
	}
	var role string
	if err := a.Store.DB.QueryRow(`SELECT COALESCE(role,'user') FROM users WHERE id=? AND tenant_id=?`, c.UserID, c.TenantID).Scan(&role); err == nil {
		return role == "admin"
	}
	return false
}

type connectorWriteReq struct {
	Type            string `json:"type"`
	Host            string `json:"host"`
	Port            int    `json:"port"`
	UseTLS          bool   `json:"use_tls"`
	BindDN          string `json:"bind_dn"`
	BindPassword    string `json:"bind_password"`
	BaseDN          string `json:"base_dn"`
	UserFilter      string `json:"user_filter"`
	Enabled         *bool  `json:"enabled"`
	AutoSync        *bool  `json:"auto_sync"`
	SyncIntervalMin int    `json:"sync_interval_min"`
	JitProvision    *bool  `json:"jit_provision"`
	MissingPolicy   string `json:"missing_policy"` // mark | disable
}

func normalizeConnectorReq(req *connectorWriteReq) error {
	if req.Type != "windows_ad" && req.Type != "freeipa" {
		return errInvalidConnector
	}
	req.Host = strings.TrimSpace(req.Host)
	req.BindDN = strings.TrimSpace(req.BindDN)
	req.BaseDN = strings.TrimSpace(req.BaseDN)
	req.UserFilter = strings.TrimSpace(req.UserFilter)
	if req.Host == "" {
		return errInvalidConnector
	}
	// Accept classic DN or UPN (user@domain.tld).
	if req.BindDN != "" && !looksLikeBindIdentity(req.BindDN) {
		return errInvalidBindDN
	}
	if req.MissingPolicy != "" && req.MissingPolicy != "mark" && req.MissingPolicy != "disable" {
		return errInvalidConnector
	}
	if req.Port == 0 {
		if req.UseTLS {
			req.Port = 636
		} else {
			req.Port = 389
		}
	}
	if req.UserFilter == "" {
		if req.Type == "freeipa" {
			req.UserFilter = "(uid={username})"
		} else {
			req.UserFilter = "(sAMAccountName={username})"
		}
	}
	return nil
}

var (
	errInvalidConnector = errString("invalid")
	errInvalidBindDN    = errString("bind_dn must be DN or user@domain")
)

type errString string

func (e errString) Error() string { return string(e) }

func looksLikeBindIdentity(s string) bool {
	// UPN: local@domain.tld (at least one dot in domain side is preferred but not required)
	if i := strings.IndexByte(s, '@'); i > 0 && i < len(s)-1 && !strings.Contains(s[:i], " ") {
		return true
	}
	// LDAP DN: contains = and comma, or starts with cn=/uid=/…
	low := strings.ToLower(s)
	if strings.Contains(s, "=") && (strings.Contains(low, "dc=") || strings.Contains(low, "ou=") || strings.Contains(low, "cn=") || strings.Contains(low, "uid=")) {
		return true
	}
	return false
}

func (a *App) handleCreateConnector(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	var req connectorWriteReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if err := normalizeConnectorReq(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if _, err := probeDirectory(ldapTargetFromReq(req, req.BindPassword)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	id := uuid.NewString()
	tls := 0
	if req.UseTLS {
		tls = 1
	}
	encPass, err := authutil.EncryptSecret(a.Cfg.JWTSecret, req.BindPassword)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	autoSync := 0
	if req.AutoSync != nil && *req.AutoSync {
		autoSync = 1
	}
	syncInt := req.SyncIntervalMin
	if syncInt < 5 {
		syncInt = 60
	}
	jit := 1
	if req.JitProvision != nil && !*req.JitProvision {
		jit = 0
	}
	if req.MissingPolicy == "" {
		req.MissingPolicy = "mark"
	}
	_, err = a.Store.DB.Exec(`INSERT INTO directory_connectors(id,tenant_id,type,host,port,use_tls,bind_dn,bind_password,base_dn,user_filter,attr_map_json,enabled,auto_sync,sync_interval_min,jit_provision,missing_policy,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, c.TenantID, req.Type, req.Host, req.Port, tls, req.BindDN, encPass, req.BaseDN, req.UserFilter, `{}`, 1, autoSync, syncInt, jit, req.MissingPolicy, store.Now())
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	a.audit(c.TenantID, c.UserID, "directory.connector.create", "connector", id, req.Host)
	writeJSON(w, 201, map[string]any{"id": id})
}

func (a *App) handleUpdateConnector(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "id")
	var req connectorWriteReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if err := normalizeConnectorReq(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	var existingPass string
	err := a.Store.DB.QueryRow(`SELECT bind_password FROM directory_connectors WHERE id=? AND tenant_id=?`, id, c.TenantID).Scan(&existingPass)
	if err != nil {
		writeErr(w, 404, "not found")
		return
	}
	plain := a.connectorPlainPassword(existingPass, req.BindPassword)
	if _, err := probeDirectory(ldapTargetFromReq(req, plain)); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	pass := existingPass
	if strings.TrimSpace(req.BindPassword) != "" {
		enc, eerr := authutil.EncryptSecret(a.Cfg.JWTSecret, req.BindPassword)
		if eerr != nil {
			writeErr(w, 500, "internal error")
			return
		}
		pass = enc
	}
	tls := 0
	if req.UseTLS {
		tls = 1
	}
	en := 1
	if req.Enabled != nil && !*req.Enabled {
		en = 0
	} else if req.Enabled == nil {
		_ = a.Store.DB.QueryRow(`SELECT enabled FROM directory_connectors WHERE id=?`, id).Scan(&en)
	}
	autoSync := 0
	syncInt := 60
	jit := 1
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(auto_sync,0),COALESCE(sync_interval_min,60),COALESCE(jit_provision,1) FROM directory_connectors WHERE id=?`, id).Scan(&autoSync, &syncInt, &jit)
	if req.AutoSync != nil {
		if *req.AutoSync {
			autoSync = 1
		} else {
			autoSync = 0
		}
	}
	if req.SyncIntervalMin >= 5 {
		syncInt = req.SyncIntervalMin
	}
	if req.JitProvision != nil {
		if *req.JitProvision {
			jit = 1
		} else {
			jit = 0
		}
	}
	policy := req.MissingPolicy
	if policy == "" {
		_ = a.Store.DB.QueryRow(`SELECT COALESCE(missing_policy,'mark') FROM directory_connectors WHERE id=?`, id).Scan(&policy)
	}
	res, err := a.Store.DB.Exec(`UPDATE directory_connectors SET type=?, host=?, port=?, use_tls=?, bind_dn=?, bind_password=?, base_dn=?, user_filter=?, enabled=?, auto_sync=?, sync_interval_min=?, jit_provision=?, missing_policy=?
		WHERE id=? AND tenant_id=?`,
		req.Type, req.Host, req.Port, tls, req.BindDN, pass, req.BaseDN, req.UserFilter, en, autoSync, syncInt, jit, policy, id, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeErr(w, 404, "not found")
		return
	}
	a.audit(c.TenantID, c.UserID, "directory.connector.update", "connector", id, req.Host)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id})
}

func (a *App) handleDeleteConnector(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "id")
	tx, err := a.Store.DB.Begin()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer tx.Rollback()

	type boundUser struct {
		uid, role, source string
	}
	rows, err := tx.Query(`SELECT b.user_id, COALESCE(u.role,'user'), COALESCE(b.source,'sync')
		FROM directory_bindings b JOIN users u ON u.id=b.user_id
		WHERE b.connector_id=? AND b.tenant_id=?`, id, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var bound []boundUser
	for rows.Next() {
		var u boundUser
		if rows.Scan(&u.uid, &u.role, &u.source) == nil {
			bound = append(bound, u)
		}
	}
	rows.Close()

	res, err := tx.Exec(`DELETE FROM directory_connectors WHERE id=? AND tenant_id=?`, id, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeErr(w, 404, "not found")
		return
	}
	_, _ = tx.Exec(`DELETE FROM directory_bindings WHERE connector_id=? AND tenant_id=?`, id, c.TenantID)

	deletedUsers := 0
	keptLocal := 0
	for _, u := range bound {
		if u.uid == c.UserID || u.role == "admin" {
			keptLocal++
			continue
		}
		// Manual bind keeps the original local account; only the directory link is gone.
		if u.source == "bind" {
			keptLocal++
			continue
		}
		var left int
		_ = tx.QueryRow(`SELECT COUNT(1) FROM directory_bindings WHERE user_id=?`, u.uid).Scan(&left)
		if left > 0 {
			keptLocal++
			continue
		}
		if err := purgeDirectoryProvisionedUser(tx, c.TenantID, u.uid); err != nil {
			writeErr(w, 500, "删除目录用户失败："+err.Error())
			return
		}
		deletedUsers++
	}
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	a.audit(c.TenantID, c.UserID, "directory.connector.delete", "connector", id,
		fmt.Sprintf("deleted_users=%d kept=%d", deletedUsers, keptLocal))
	writeJSON(w, 200, map[string]any{"ok": true, "deleted_users": deletedUsers, "kept_users": keptLocal})
}

// purgeDirectoryProvisionedUser removes a user that came from directory sync/import/JIT,
// including their personal space membership and related rows. Caller must hold tx.
func purgeDirectoryProvisionedUser(tx *sql.Tx, tenantID, userID string) error {
	wsRows, err := tx.Query(`SELECT id FROM workspaces WHERE tenant_id=? AND owner_id=? AND kind='personal'`, tenantID, userID)
	if err != nil {
		return err
	}
	var wsIDs []string
	for wsRows.Next() {
		var id string
		if wsRows.Scan(&id) == nil {
			wsIDs = append(wsIDs, id)
		}
	}
	wsRows.Close()
	for _, wsID := range wsIDs {
		inNodes := `IN (SELECT id FROM nodes WHERE workspace_id=?)`
		_, _ = tx.Exec(`DELETE FROM trash_meta WHERE node_id `+inNodes, wsID)
		_, _ = tx.Exec(`DELETE FROM revisions WHERE node_id `+inNodes, wsID)
		_, _ = tx.Exec(`DELETE FROM acl_entries WHERE node_id `+inNodes, wsID)
		_, _ = tx.Exec(`DELETE FROM share_links WHERE node_id `+inNodes, wsID)
		_, _ = tx.Exec(`DELETE FROM favorites WHERE node_id `+inNodes, wsID)
		_, _ = tx.Exec(`DELETE FROM node_access WHERE node_id `+inNodes, wsID)
		_, _ = tx.Exec(`DELETE FROM office_edit_sessions WHERE node_id `+inNodes, wsID)
		_, _ = tx.Exec(`DELETE FROM upload_sessions WHERE workspace_id=? OR user_id=?`, wsID, userID)
		_, _ = tx.Exec(`DELETE FROM nodes WHERE workspace_id=?`, wsID)
		_, _ = tx.Exec(`DELETE FROM quotas WHERE workspace_id=?`, wsID)
		_, _ = tx.Exec(`DELETE FROM workspace_members WHERE workspace_id=?`, wsID)
		_, _ = tx.Exec(`DELETE FROM workspace_org_grants WHERE workspace_id=?`, wsID)
		_, _ = tx.Exec(`DELETE FROM watermark_rules WHERE workspace_id=?`, wsID)
		_, _ = tx.Exec(`DELETE FROM workspaces WHERE id=?`, wsID)
	}
	_, _ = tx.Exec(`DELETE FROM workspace_members WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM api_tokens WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM client_pairings WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM favorites WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM node_access WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM notifications WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM user_org_units WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM directory_bindings WHERE user_id=?`, userID)
	_, _ = tx.Exec(`DELETE FROM acl_entries WHERE principal_type='user' AND principal_id=?`, userID)
	_, err = tx.Exec(`DELETE FROM users WHERE id=? AND tenant_id=?`, userID, tenantID)
	return err
}

func (a *App) handleDirectoryBind(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		ConnectorID string `json:"connector_id"`
		Username    string `json:"username"`
		Password    string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	target, _, err := a.loadLDAPTarget(req.ConnectorID, c.TenantID, true)
	if err != nil {
		writeErr(w, 404, "connector")
		return
	}
	subject, err := a.authenticateDirectory(target, req.Username, req.Password)
	if err != nil {
		writeErr(w, 401, "directory auth failed")
		return
	}
	id := uuid.NewString()
	_, err = a.Store.DB.Exec(`INSERT INTO directory_bindings(id,tenant_id,user_id,connector_id,directory_subject,directory_username,bound_at,bound_by)
		VALUES(?,?,?,?,?,?,?,?)`, id, c.TenantID, c.UserID, req.ConnectorID, subject, req.Username, store.Now(), c.UserID)
	if err != nil {
		writeErr(w, 409, "already bound")
		return
	}
	a.audit(c.TenantID, c.UserID, "directory.bind", "connector", req.ConnectorID, req.Username)
	writeJSON(w, 201, map[string]any{"id": id, "directory_subject": subject})
}

func (a *App) handleDirectoryUnbind(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		ConnectorID string `json:"connector_id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM directory_bindings WHERE user_id=? AND connector_id=? AND tenant_id=?`, c.UserID, req.ConnectorID, c.TenantID)
	a.audit(c.TenantID, c.UserID, "directory.unbind", "connector", req.ConnectorID, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleDirectoryLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ConnectorID string `json:"connector_id"`
		Username    string `json:"username"`
		Password    string `json:"password"`
		Remember    bool   `json:"remember"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	ipKey := "ip:" + clientIP(r)
	acctKey := "dir:" + req.ConnectorID + ":" + req.Username
	if !a.loginLimiter.allow(ipKey) || !a.loginLimiter.allow(acctKey) {
		writeErr(w, 429, "too many login attempts")
		return
	}
	target, _, err := a.loadLDAPTarget(req.ConnectorID, "", false)
	if err != nil {
		a.loginLimiter.recordFailure(ipKey)
		a.loginLimiter.recordFailure(acctKey)
		writeErr(w, 401, "invalid credentials")
		return
	}
	var tenantID string
	var jit int
	err = a.Store.DB.QueryRow(`SELECT tenant_id,COALESCE(jit_provision,1) FROM directory_connectors WHERE id=? AND enabled=1`, req.ConnectorID).
		Scan(&tenantID, &jit)
	if err != nil {
		a.loginLimiter.recordFailure(ipKey)
		a.loginLimiter.recordFailure(acctKey)
		writeErr(w, 401, "invalid credentials")
		return
	}
	subject, err := a.authenticateDirectory(target, req.Username, req.Password)
	if err != nil {
		a.loginLimiter.recordFailure(ipKey)
		a.loginLimiter.recordFailure(acctKey)
		writeErr(w, 401, "invalid credentials")
		return
	}
	var userID, email string
	var disabled, autoDisabled int
	err = a.Store.DB.QueryRow(`SELECT u.id,u.email,COALESCE(u.disabled,0),COALESCE(b.auto_disabled,0) FROM directory_bindings b JOIN users u ON u.id=b.user_id
		WHERE b.connector_id=? AND b.directory_subject=? AND b.tenant_id=?`, req.ConnectorID, subject, tenantID).Scan(&userID, &email, &disabled, &autoDisabled)
	switch {
	case err == nil && disabled == 1 && autoDisabled == 1:
		// disabled only because the account vanished from the directory, yet the directory just
		// authenticated it again: it is back, so re-enable.
		_, _ = a.Store.DB.Exec(`UPDATE users SET disabled=0 WHERE id=?`, userID)
		_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET auto_disabled=0 WHERE user_id=? AND connector_id=?`, userID, req.ConnectorID)
		a.audit(tenantID, userID, "directory.account.reenable", "user", userID, "reappeared in directory")
	case err == nil && disabled == 1:
		writeErr(w, 403, "account disabled")
		return
	case err != nil:
		if jit == 1 {
			var pErr error
			userID, email, _, pErr = a.provisionDirectoryUser(tenantID, req.ConnectorID, target.Type, target.Host, target.BaseDN, DirectoryUser{
				Username:    req.Username,
				DisplayName: req.Username,
				Email:       directoryAccountEmail(req.Username, target.BaseDN, target.Host),
				Source:      "jit",
			}, "")
			if pErr != nil {
				writeErr(w, 500, "internal error")
				return
			}
			a.audit(tenantID, userID, "directory.jit.provision", "user", userID, req.Username)
		} else {
			a.loginLimiter.recordFailure(ipKey)
			a.loginLimiter.recordFailure(acctKey)
			writeErr(w, 401, "invalid credentials")
			return
		}
	}
	_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET status='active', last_seen_at=? WHERE user_id=? AND connector_id=?`, store.Now(), userID, req.ConnectorID)
	a.loginLimiter.reset(ipKey)
	a.loginLimiter.reset(acctKey)
	tok, cookieTTL, err := a.issueLoginSession(userID, tenantID, email, req.Remember)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	a.tagSession(tok, r)
	setSessionCookie(w, r, tok, cookieTTL)
	a.audit(tenantID, userID, "auth.login.directory", "user", userID, target.Type)
	writeJSON(w, 200, map[string]any{"token": tok, "user_id": userID, "remember": req.Remember})
}

func (a *App) authenticateDirectory(t ldapTarget, username, password string) (string, error) {
	if a.Cfg.MockDirectoryEnable && isMockDirectoryHost(t.Host) {
		pw, ok := a.MockDirUsers[username]
		if !ok || pw != password {
			return "", sql.ErrNoRows
		}
		prefix := "ad"
		if t.Type == "freeipa" {
			prefix = "ipa"
		}
		return prefix + ":" + username, nil
	}
	subject, err := authenticateDirectoryUser(t, username, password)
	if err != nil {
		return "", sql.ErrNoRows
	}
	return subject, nil
}

func ldapTargetFromReq(req connectorWriteReq, password string) ldapTarget {
	return ldapTarget{
		Type: req.Type, Host: req.Host, Port: req.Port, UseTLS: req.UseTLS,
		BindDN: req.BindDN, Password: password, BaseDN: req.BaseDN, UserFilter: req.UserFilter,
	}
}

func (a *App) connectorPlainPassword(stored, submitted string) string {
	if strings.TrimSpace(submitted) != "" {
		return submitted
	}
	plain, err := authutil.DecryptSecret(a.Cfg.JWTSecret, stored)
	if err != nil {
		return ""
	}
	return plain
}

func (a *App) loadLDAPTarget(id, tenantID string, enabledOnly bool) (ldapTarget, string, error) {
	q := `SELECT type,host,COALESCE(port,0),COALESCE(use_tls,0),COALESCE(bind_dn,''),COALESCE(bind_password,''),COALESCE(base_dn,''),COALESCE(user_filter,''),COALESCE(missing_policy,'mark') FROM directory_connectors WHERE id=?`
	args := []any{id}
	if tenantID != "" {
		q += ` AND tenant_id=?`
		args = append(args, tenantID)
	}
	if enabledOnly {
		q += ` AND enabled=1`
	}
	var t ldapTarget
	var useTLS int
	var enc, policy string
	err := a.Store.DB.QueryRow(q, args...).Scan(&t.Type, &t.Host, &t.Port, &useTLS, &t.BindDN, &enc, &t.BaseDN, &t.UserFilter, &policy)
	if err != nil {
		return ldapTarget{}, "", err
	}
	t.UseTLS = useTLS == 1
	t.Password = a.connectorPlainPassword(enc, "")
	return t, policy, nil
}

func (a *App) handleTestConnector(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	var req struct {
		ID string `json:"id"`
		connectorWriteReq
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if err := normalizeConnectorReq(&req.connectorWriteReq); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	password := req.BindPassword
	if strings.TrimSpace(password) == "" && req.ID != "" {
		stored, _, err := a.loadLDAPTarget(req.ID, c.TenantID, false)
		if err != nil {
			writeErr(w, 404, "not found")
			return
		}
		password = stored.Password
	}
	msg, err := probeDirectory(ldapTargetFromReq(req.connectorWriteReq, password))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "message": msg})
}

func (a *App) handleAuditList(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if c.ShareMode || !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin required")
		return
	}
	limit := 200
	if r.URL.Query().Get("format") == "csv" {
		limit = 5000
	}
	rows, err := a.Store.DB.Query(`SELECT id,actor_id,action,resource_type,resource_id,detail,created_at FROM audit_events WHERE tenant_id=? ORDER BY created_at DESC LIMIT ?`, c.TenantID, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	type rowT struct {
		id, action, created    string
		actor, rt, rid, detail sql.NullString
	}
	var raw []rowT
	for rows.Next() {
		var x rowT
		_ = rows.Scan(&x.id, &x.actor, &x.action, &x.rt, &x.rid, &x.detail, &x.created)
		raw = append(raw, x)
	}
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"audit.csv\"")
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"created_at", "actor_id", "action", "resource_type", "resource_id", "detail"})
		for _, x := range raw {
			_ = cw.Write([]string{x.created, x.actor.String, x.action, x.rt.String, x.rid.String, x.detail.String})
		}
		cw.Flush()
		return
	}
	var items []map[string]any
	for _, x := range raw {
		items = append(items, map[string]any{"id": x.id, "actor_id": x.actor.String, "action": x.action, "resource_type": x.rt.String, "resource_id": x.rid.String, "detail": x.detail.String, "created_at": x.created})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handleCreateAPIToken(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.Cfg.Features.OpenAPI {
		writeErr(w, 403, "disabled")
		return
	}
	var req struct {
		Name       string `json:"name"`
		ExpireDays int    `json:"expire_days"`
	}
	if err := readJSON(r, &req); err != nil || req.Name == "" {
		writeErr(w, 400, "name required")
		return
	}
	days := req.ExpireDays
	if days <= 0 {
		days = 90
	}
	if days > 365 {
		days = 365
	}
	exp := time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour).Format(time.RFC3339Nano)
	raw, _ := authutil.RandomToken(24)
	id := uuid.NewString()
	_, err := a.Store.DB.Exec(`INSERT INTO api_tokens(id,tenant_id,user_id,name,token_hash,created_at,revoked,expires_at) VALUES(?,?,?,?,?,?,0,?)`,
		id, c.TenantID, c.UserID, req.Name, authutil.SHA256Hex(raw), store.Now(), exp)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "token": raw, "name": req.Name, "expires_at": exp})
}

func (a *App) handleListAPITokens(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`SELECT id,name,created_at,expires_at,revoked FROM api_tokens WHERE user_id=? AND tenant_id=? ORDER BY created_at DESC`, c.UserID, c.TenantID)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, created string
		var exp sql.NullString
		var revoked int
		_ = rows.Scan(&id, &name, &created, &exp, &revoked)
		items = append(items, map[string]any{
			"id": id, "name": name, "created_at": created, "expires_at": exp.String, "revoked": revoked == 1,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handleRevokeAPIToken(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	tid := chiURLParam(r, "tokenID")
	res, err := a.Store.DB.Exec(`UPDATE api_tokens SET revoked=1 WHERE id=? AND user_id=? AND tenant_id=?`, tid, c.UserID, c.TenantID)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeErr(w, 404, "not found")
		return
	}
	a.audit(c.TenantID, c.UserID, "api_token.revoke", "api_token", tid, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleYjsGet(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.Cfg.Features.YjsPreview {
		writeErr(w, 403, "disabled")
		return
	}
	docID := chiURLParam(r, "docID")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, docID, nil)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var snap []byte
	err = a.Store.DB.QueryRow(`SELECT snapshot FROM yjs_docs WHERE doc_id=?`, docID).Scan(&snap)
	if err != nil {
		writeJSON(w, 200, map[string]any{"doc_id": docID, "snapshot": ""})
		return
	}
	writeJSON(w, 200, map[string]any{"doc_id": docID, "snapshot": string(snap)})
}

func (a *App) handleYjsPut(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	docID := chiURLParam(r, "docID")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, docID, nil)
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		Snapshot string `json:"snapshot"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	_, err = a.Store.DB.Exec(`INSERT INTO yjs_docs(doc_id,tenant_id,snapshot,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(doc_id) DO UPDATE SET snapshot=excluded.snapshot, updated_at=excluded.updated_at`,
		docID, c.TenantID, []byte(req.Snapshot), store.Now())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleQuota(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	ws := r.URL.Query().Get("workspace_id")
	a.reclaimExpiredUploads(ws)
	var limit, used, reserved int64
	err := a.Store.DB.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=? AND tenant_id=?`, ws, c.TenantID).
		Scan(&limit, &used, &reserved)
	if err != nil {
		writeErr(w, 404, "not found")
		return
	}
	writeJSON(w, 200, map[string]any{"limit_bytes": limit, "used_bytes": used, "reserved_bytes": reserved})
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"status": "ok", "product": "Fasteda Drive",
		"version": version.Version, "build": version.BuildID,
		"office":   a.Cfg.Office.Provider,
		"ds_url":   a.Cfg.Office.DSURL,
		"ds_ready": a.documentServerHealthy(),
	})
}
