package server

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/filetype"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

func (a *App) touchAccess(userID, nodeID string) {
	if userID == "" || nodeID == "" || strings.HasPrefix(userID, "share:") {
		return
	}
	now := store.Now()
	_, _ = a.Store.DB.Exec(`INSERT INTO node_access(user_id,node_id,accessed_at) VALUES(?,?,?)
		ON CONFLICT(user_id,node_id) DO UPDATE SET accessed_at=excluded.accessed_at`, userID, nodeID, now)
}

func (a *App) nodeItemMap(id, name, typ string, size int64, hash, updated string, favorited bool) map[string]any {
	kind := string(filetype.KindFolder)
	if typ != "folder" {
		kind = string(filetype.KindOf(name))
	}
	return map[string]any{
		"id": id, "name": name, "type": typ, "size": size, "kind": kind,
		"mime": filetype.MimeOf(name), "can_builtin_edit": filetype.CanBuiltinEdit(name),
		"needs_document_server": filetype.NeedsDocumentServer(name),
		"content_hash": hash, "updated_at": updated, "favorited": favorited,
	}
}

func (a *App) isFavorited(userID, nodeID string) bool {
	var n int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM favorites WHERE user_id=? AND node_id=?`, userID, nodeID).Scan(&n)
	return n > 0
}

func (a *App) handleListRecents(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`
		SELECT n.id,n.name,n.type,n.size,n.content_hash,n.updated_at,a.accessed_at
		FROM node_access a JOIN nodes n ON n.id=a.node_id
		WHERE a.user_id=? AND n.tenant_id=? AND n.status='active'
		ORDER BY a.accessed_at DESC LIMIT 100`, c.UserID, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, typ string
		var size int64
		var hash, updated, accessed sql.NullString
		_ = rows.Scan(&id, &name, &typ, &size, &hash, &updated, &accessed)
		m := a.nodeItemMap(id, name, typ, size, hash.String, updated.String, a.isFavorited(c.UserID, id))
		m["accessed_at"] = accessed.String
		items = append(items, m)
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handleListFavorites(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`
		SELECT n.id,n.name,n.type,n.size,n.content_hash,n.updated_at,f.created_at
		FROM favorites f JOIN nodes n ON n.id=f.node_id
		WHERE f.user_id=? AND n.tenant_id=? AND n.status='active'
		ORDER BY f.created_at DESC`, c.UserID, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, typ string
		var size int64
		var hash, updated, created sql.NullString
		_ = rows.Scan(&id, &name, &typ, &size, &hash, &updated, &created)
		m := a.nodeItemMap(id, name, typ, size, hash.String, updated.String, true)
		m["favorited_at"] = created.String
		items = append(items, m)
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handleAddFavorite(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	_, _ = a.Store.DB.Exec(`INSERT OR IGNORE INTO favorites(user_id,node_id,created_at) VALUES(?,?,?)`, c.UserID, id, store.Now())
	writeJSON(w, 200, map[string]any{"ok": true, "favorited": true})
}

func (a *App) handleRemoveFavorite(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	_, _ = a.Store.DB.Exec(`DELETE FROM favorites WHERE user_id=? AND node_id=?`, c.UserID, id)
	writeJSON(w, 200, map[string]any{"ok": true, "favorited": false})
}

func (a *App) handleSharedWithMe(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`
		SELECT DISTINCT n.id,n.name,n.type,n.size,n.content_hash,n.updated_at,ae.permission
		FROM acl_entries ae JOIN nodes n ON n.id=ae.node_id
		WHERE ae.tenant_id=? AND ae.principal_type='user' AND ae.principal_id=? AND n.status='active'
		  AND n.parent_id IS NOT NULL
		  AND NOT EXISTS (
		    SELECT 1 FROM workspaces w JOIN workspace_members wm ON wm.workspace_id=w.id
		    WHERE w.id=n.workspace_id AND w.kind='personal' AND wm.user_id=? AND wm.role='owner'
		  )
		ORDER BY n.updated_at DESC LIMIT 200`, c.TenantID, c.UserID, c.UserID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, typ, perm string
		var size int64
		var hash, updated sql.NullString
		_ = rows.Scan(&id, &name, &typ, &size, &hash, &updated, &perm)
		m := a.nodeItemMap(id, name, typ, size, hash.String, updated.String, a.isFavorited(c.UserID, id))
		m["shared_permission"] = perm
		items = append(items, m)
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handleGetACL(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var inherit int
	var allowDL sql.NullInt64
	_ = a.Store.DB.QueryRow(`SELECT inherit_acl, allow_download FROM nodes WHERE id=?`, id).Scan(&inherit, &allowDL)
	rows, err := a.Store.DB.Query(`
		SELECT ae.id, ae.principal_type, ae.principal_id, ae.permission, u.email, u.display_name
		FROM acl_entries ae LEFT JOIN users u ON u.id=ae.principal_id AND ae.principal_type='user'
		WHERE ae.node_id=? ORDER BY ae.created_at`, id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var entries []map[string]any
	for rows.Next() {
		var eid, ptype, pid, permission string
		var email, name sql.NullString
		_ = rows.Scan(&eid, &ptype, &pid, &permission, &email, &name)
		entries = append(entries, map[string]any{
			"id": eid, "principal_type": ptype, "principal_id": pid, "permission": permission,
			"email": email.String, "display_name": name.String,
		})
	}
	if entries == nil {
		entries = []map[string]any{}
	}
	adl := true
	if allowDL.Valid {
		adl = allowDL.Int64 == 1
	}
	writeJSON(w, 200, map[string]any{
		"inherit_acl": inherit == 1, "allow_download": adl, "entries": entries, "can_manage": perm.Allows(PermManage),
	})
}

func (a *App) handleDeleteACLEntry(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	entryID := chiURLParam(r, "entryID")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermManage) {
		writeErr(w, 403, "forbidden")
		return
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM acl_entries WHERE id=? AND node_id=?`, entryID, id)
	a.audit(c.TenantID, c.UserID, "acl.delete", "node", id, entryID)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleSearchUsers(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if c.ShareMode {
		writeErr(w, 403, "forbidden")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n < 50 {
		limit = n
	}
	// 转义 LIKE 通配符；以输入开头的（邮箱 / 姓名）排在前面，其次是包含输入的
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
	prefix, contains := esc+"%", "%"+esc+"%"
	exclude := r.URL.Query().Get("exclude_workspace")
	excludeOrg := r.URL.Query().Get("exclude_org")
	rows, err := a.Store.DB.Query(`
		SELECT id,email,display_name FROM users
		WHERE tenant_id=? AND COALESCE(disabled,0)=0
		  AND (?='' OR email LIKE ? ESCAPE '\' OR display_name LIKE ? ESCAPE '\')
		  AND (?='' OR id NOT IN (SELECT user_id FROM workspace_members WHERE workspace_id=?))
		  AND (?='' OR id NOT IN (SELECT user_id FROM user_org_units WHERE org_unit_id=?))
		ORDER BY CASE WHEN ?<>'' AND (email LIKE ? ESCAPE '\' OR display_name LIKE ? ESCAPE '\') THEN 0 ELSE 1 END, email
		LIMIT ?`, c.TenantID, q, contains, contains, exclude, exclude, excludeOrg, excludeOrg, q, prefix, prefix, limit)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, email, name string
		_ = rows.Scan(&id, &email, &name)
		items = append(items, map[string]any{"id": id, "email": email, "display_name": name})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// handleOrgUnitMembersBatch 批量把用户加入 / 移出部门（user_ids 或 emails 均可）。
func (a *App) handleOrgUnitMembersBatch(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	oid := chiURLParam(r, "orgID")
	var own int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM org_units WHERE id=? AND tenant_id=?`, oid, c.TenantID).Scan(&own); err != nil || own == 0 {
		writeErr(w, 404, "department not found")
		return
	}
	var req struct {
		Action  string   `json:"action"` // add | remove
		UserIDs []string `json:"user_ids"`
		Emails  []string `json:"emails"`
	}
	if err := readJSON(r, &req); err != nil || (req.Action != "add" && req.Action != "remove") {
		writeErr(w, 400, "action must be add or remove")
		return
	}
	type skip struct {
		Who    string `json:"who"`
		Reason string `json:"reason"`
	}
	var skipped []skip
	ids := map[string]string{} // user_id -> 展示名
	for _, id := range req.UserIDs {
		var email string
		if err := a.Store.DB.QueryRow(`SELECT email FROM users WHERE id=? AND tenant_id=?`, id, c.TenantID).Scan(&email); err != nil {
			skipped = append(skipped, skip{id, "用户不存在"})
			continue
		}
		ids[id] = email
	}
	for _, em := range req.Emails {
		em = strings.TrimSpace(em)
		if em == "" {
			continue
		}
		var id, email string
		if err := a.Store.DB.QueryRow(`SELECT id,email FROM users WHERE lower(email)=lower(?) AND tenant_id=?`, em, c.TenantID).Scan(&id, &email); err != nil {
			skipped = append(skipped, skip{em, "用户不存在"})
			continue
		}
		ids[id] = email
	}
	done := 0
	for id, email := range ids {
		if req.Action == "add" {
			res, err := a.Store.DB.Exec(`INSERT OR IGNORE INTO user_org_units(user_id,org_unit_id) VALUES(?,?)`, id, oid)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				skipped = append(skipped, skip{email, "已在该部门"})
				continue
			}
		} else {
			res, err := a.Store.DB.Exec(`DELETE FROM user_org_units WHERE user_id=? AND org_unit_id=?`, id, oid)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			if n, _ := res.RowsAffected(); n == 0 {
				skipped = append(skipped, skip{email, "不在该部门"})
				continue
			}
		}
		done++
	}
	if done > 0 {
		a.syncAllOrgGrants(c.TenantID)
	}
	if skipped == nil {
		skipped = []skip{}
	}
	writeJSON(w, 200, map[string]any{"done": done, "skipped": skipped})
}

// putBlobBytes stores data on the storage location of workspace wsID ("" = built-in location).
func (a *App) putBlobBytes(wsID string, data []byte) (hash string, err error) {
	sum := sha256.Sum256(data)
	hash = hex.EncodeToString(sum[:])
	storageID := store.BuiltinStorageID
	if wsID != "" {
		storageID = a.Store.WorkspaceStorage(wsID)
	}
	return hash, a.Store.WriteBlob(storageID, hash, data)
}

func (a *App) handleCreateDoc(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	parentID := chiURLParam(r, "id")
	var req struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	name := strings.TrimSpace(req.Name)
	if name != "" && !isValidNodeName(name) {
		writeErr(w, 400, "invalid name")
		return
	}
	var data []byte
	var err error
	switch kind {
	case "txt", "text":
		if name == "" {
			name = "未命名.txt"
		}
		if !strings.Contains(name, ".") && filetype.KindOf(name) != "text" {
			name += ".txt"
		}
		data = []byte("")
	case "md", "markdown":
		if name == "" {
			name = "未命名.md"
		}
		if !strings.Contains(name, ".") {
			name += ".md"
		}
		data = []byte("# 标题\n\n")
	case "json":
		if name == "" {
			name = "未命名.json"
		}
		if !strings.Contains(name, ".") {
			name += ".json"
		}
		data = []byte("{\n  \n}\n")
	case "csv":
		if name == "" {
			name = "未命名.csv"
		}
		if !strings.Contains(name, ".") {
			name += ".csv"
		}
		data = []byte("列1,列2,列3\n,,\n")
	case "html", "htm":
		if name == "" {
			name = "未命名.html"
		}
		if !strings.Contains(name, ".") {
			name += ".html"
		}
		data = []byte("<!doctype html>\n<html lang=\"zh-CN\">\n<head>\n  <meta charset=\"utf-8\">\n  <title>标题</title>\n</head>\n<body>\n  \n</body>\n</html>\n")
	case "docx", "doc":
		if name == "" {
			name = "未命名.docx"
		}
		if !strings.HasSuffix(strings.ToLower(name), ".docx") {
			name += ".docx"
		}
		data = blankDocx
	case "xlsx", "xls", "sheet":
		if name == "" {
			name = "未命名.xlsx"
		}
		if !strings.HasSuffix(strings.ToLower(name), ".xlsx") {
			name += ".xlsx"
		}
		data = blankXlsx
	case "pptx", "ppt", "slide":
		if name == "" {
			name = "未命名.pptx"
		}
		if !strings.HasSuffix(strings.ToLower(name), ".pptx") {
			name += ".pptx"
		}
		data = blankPptx
	default:
		writeErr(w, 400, "kind must be txt|md|json|csv|html|docx|xlsx|pptx")
		return
	}
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, parentID, nil)
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	var wsID string
	_ = a.Store.DB.QueryRow(`SELECT workspace_id FROM nodes WHERE id=?`, parentID).Scan(&wsID)
	name = a.uniqueChildName(parentID, name)
	hash, err := a.putBlobBytes(wsID, data)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	nodeID := uuid.NewString()
	revID := uuid.NewString()
	now := store.Now()
	size := int64(len(data))
	tx, err := a.Store.DB.Begin()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,content_hash,current_revision_id,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,?,?,'file','active',?,?,?,1,?,?,?,?)`,
		nodeID, c.TenantID, wsID, parentID, name, size, hash, revID, c.UserID, c.UserID, now, now)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, revID, c.TenantID, nodeID, hash, 1, c.UserID, "create", "create-doc", now)
	_, _ = tx.Exec(`UPDATE quotas SET used_bytes=used_bytes+? WHERE workspace_id=? AND tenant_id=?`, size, wsID, c.TenantID)
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	a.audit(c.TenantID, c.UserID, "file.create", "node", nodeID, name)
	a.touchAccess(c.UserID, nodeID)
	writeJSON(w, 201, map[string]any{"id": nodeID, "name": name, "size": size, "kind": filetype.KindOf(name)})
}

const zipMaxBytes int64 = 512 << 20

func (a *App) handleBatchZip(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 {
		writeErr(w, 400, "ids required")
		return
	}
	var files []zipFileEnt
	var total int64
	var wsID string
	for _, id := range req.IDs {
		perm, allowDL, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
		if err != nil || !perm.Allows(PermView) || !allowDL {
			continue
		}
		var name, typ, status, nodeWS string
		var size int64
		var hash sql.NullString
		if err := a.Store.DB.QueryRow(`SELECT name,type,status,workspace_id,size,content_hash FROM nodes WHERE id=? AND tenant_id=?`, id, c.TenantID).
			Scan(&name, &typ, &status, &nodeWS, &size, &hash); err != nil || status != "active" {
			continue
		}
		if wsID == "" {
			wsID = nodeWS
		} else if nodeWS != wsID {
			writeErr(w, 400, "cross workspace not allowed")
			return
		}
		if typ == "folder" {
			a.collectFilesRecursive(id, name, &files, &total)
			continue
		}
		if hash.String == "" {
			continue
		}
		total += size
		files = append(files, zipFileEnt{name: name, hash: hash.String, size: size})
	}
	if len(files) == 0 {
		writeErr(w, 400, "no downloadable files")
		return
	}
	if total > zipMaxBytes {
		writeErr(w, 413, "zip too large (max 512MB)")
		return
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	usedNames := map[string]int{}
	for _, f := range files {
		n := f.name
		if c := usedNames[n]; c > 0 {
			ext := filepath.Ext(n)
			base := strings.TrimSuffix(n, ext)
			n = fmt.Sprintf("%s (%d)%s", base, c, ext)
		}
		usedNames[f.name]++
		wtr, err := zw.Create(n)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(a.Store.BlobPath(f.hash))
		if err != nil {
			continue
		}
		_, _ = wtr.Write(data)
	}
	_ = zw.Close()
	hash, err := a.putBlobBytes("", buf.Bytes())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	zipName := "download-" + time.Now().Format("20060102-150405") + ".zip"
	a.audit(c.TenantID, c.UserID, "file.batch_zip", "blob", hash, zipName)
	writeJSON(w, 200, map[string]any{
		"url": a.signBlobURL(hash, zipName, 15*time.Minute), "filename": zipName, "size": buf.Len(),
	})
}

func (a *App) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	var req struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if err := readJSON(r, &req); err != nil || req.Email == "" || req.Password == "" {
		writeErr(w, 400, "email and password required")
		return
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Email
	}
	hash, err := authutil.HashPassword(req.Password)
	if err != nil {
		writeErr(w, 500, "hash failed")
		return
	}
	uid := uuid.NewString()
	now := store.Now()
	_, err = a.Store.DB.Exec(`INSERT INTO users(id,tenant_id,email,display_name,password_hash,created_at,disabled) VALUES(?,?,?,?,?,?,0)`,
		uid, c.TenantID, req.Email, req.DisplayName, hash, now)
	if err != nil {
		writeErr(w, 409, "email exists")
		return
	}
	_, _, _ = a.createWorkspaceRecord(c.TenantID, uid, "我的文件", "personal", "owner", true, false, "")
	a.enrollUserIntoCompanySpaces(c.TenantID, uid)
	a.enrollUserIntoEveryoneSpaces(c.TenantID, uid)
	a.audit(c.TenantID, c.UserID, "admin.user.create", "user", uid, req.Email)
	writeJSON(w, 201, map[string]any{"id": uid, "email": req.Email, "display_name": req.DisplayName})
}

func (a *App) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	uid := chiURLParam(r, "userID")
	var req struct {
		DisplayName *string `json:"display_name"`
		Disabled    *bool   `json:"disabled"`
		Password    *string `json:"password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	var tid string
	if err := a.Store.DB.QueryRow(`SELECT tenant_id FROM users WHERE id=?`, uid).Scan(&tid); err != nil || tid != c.TenantID {
		writeErr(w, 404, "not found")
		return
	}
	if req.DisplayName != nil && strings.TrimSpace(*req.DisplayName) != "" {
		_, _ = a.Store.DB.Exec(`UPDATE users SET display_name=? WHERE id=?`, strings.TrimSpace(*req.DisplayName), uid)
	}
	if req.Disabled != nil {
		v := 0
		if *req.Disabled {
			v = 1
		}
		if uid == c.UserID && v == 1 {
			writeErr(w, 400, "cannot disable self")
			return
		}
		_, _ = a.Store.DB.Exec(`UPDATE users SET disabled=? WHERE id=?`, v, uid)
		a.syncEveryoneGrants(c.TenantID)
	}
	if req.Password != nil && *req.Password != "" {
		hash, err := authutil.HashPassword(*req.Password)
		if err == nil {
			_, _ = a.Store.DB.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hash, uid)
		}
	}
	a.audit(c.TenantID, c.UserID, "admin.user.update", "user", uid, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleSetUserOrg(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	uid := chiURLParam(r, "userID")
	var req struct {
		OrgUnitIDs []string `json:"org_unit_ids"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM user_org_units WHERE user_id=?`, uid)
	for _, oid := range req.OrgUnitIDs {
		_, _ = a.Store.DB.Exec(`INSERT OR IGNORE INTO user_org_units(user_id,org_unit_id) VALUES(?,?)`, uid, oid)
	}
	a.syncAllOrgGrants(c.TenantID)
	writeJSON(w, 200, map[string]any{"ok": true})
}

