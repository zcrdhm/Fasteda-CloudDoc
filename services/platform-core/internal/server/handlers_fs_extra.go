package server

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"

	"github.com/fasteda/drive/internal/filetype"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

func (a *App) uniqueChildName(parentID, base string) string {
	name := strings.TrimSpace(base)
	if name == "" {
		name = "未命名"
	}
	var n int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM nodes WHERE parent_id=? AND name=? AND status='active'`, parentID, name).Scan(&n)
	if n == 0 {
		return name
	}
	for i := 1; i < 1000; i++ {
		cand := name + " (" + strconv.Itoa(i) + ")"
		_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM nodes WHERE parent_id=? AND name=? AND status='active'`, parentID, cand).Scan(&n)
		if n == 0 {
			return cand
		}
	}
	return name + " " + uuid.NewString()[:8]
}

func (a *App) handleRename(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	var req struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeErr(w, 400, "name required")
		return
	}
	name := strings.TrimSpace(req.Name)
	if !isValidNodeName(name) {
		writeErr(w, 400, "invalid name")
		return
	}
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	var parent sql.NullString
	var status string
	if err := a.Store.DB.QueryRow(`SELECT parent_id,status FROM nodes WHERE id=? AND tenant_id=?`, id, c.TenantID).Scan(&parent, &status); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if status != "active" {
		writeErr(w, 400, "not active")
		return
	}
	if !parent.Valid {
		writeErr(w, 400, "cannot rename root")
		return
	}
	var clash int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM nodes WHERE parent_id=? AND name=? AND status='active' AND id!=?`, parent.String, name, id).Scan(&clash)
	if clash > 0 {
		writeErr(w, 409, "name conflict")
		return
	}
	_, err = a.Store.DB.Exec(`UPDATE nodes SET name=?, updated_at=?, updated_by=? WHERE id=?`, name, store.Now(), c.UserID, id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	a.audit(c.TenantID, c.UserID, "file.rename", "node", id, name)
	writeJSON(w, 200, map[string]any{"ok": true, "id": id, "name": name})
}

func (a *App) handleCopyNode(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	var req struct {
		ParentID string `json:"parent_id"`
	}
	_ = readJSON(r, &req)
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var name, typ, status, wsID string
	var parent sql.NullString
	var size int64
	var hash, rev sql.NullString
	if err := a.Store.DB.QueryRow(`SELECT name,type,status,workspace_id,parent_id,size,content_hash,current_revision_id FROM nodes WHERE id=? AND tenant_id=?`,
		id, c.TenantID).Scan(&name, &typ, &status, &wsID, &parent, &size, &hash, &rev); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if status != "active" {
		writeErr(w, 400, "not active")
		return
	}
	targetParent := req.ParentID
	if targetParent == "" {
		if !parent.Valid {
			writeErr(w, 400, "parent_id required")
			return
		}
		targetParent = parent.String
	}
	pperm, _, err := a.effectivePerm(c.TenantID, c.UserID, targetParent, nil)
	if err != nil || !pperm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden target")
		return
	}
	var targetWS, targetType, targetStatus string
	if err := a.Store.DB.QueryRow(`SELECT workspace_id,type,status FROM nodes WHERE id=? AND tenant_id=?`, targetParent, c.TenantID).
		Scan(&targetWS, &targetType, &targetStatus); err != nil || targetType != "folder" || targetStatus != "active" {
		writeErr(w, 400, "target must be folder")
		return
	}
	if targetWS != wsID {
		writeErr(w, 400, "cross workspace not allowed")
		return
	}
	newID, err := a.copyNodeRecursive(c.TenantID, c.UserID, id, targetParent, true)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	a.audit(c.TenantID, c.UserID, "file.copy", "node", id, newID)
	writeJSON(w, 201, map[string]any{"id": newID})
}

func (a *App) copyNodeRecursive(tenantID, userID, srcID, destParent string, renameIfClash bool) (string, error) {
	var name, typ, status, wsID string
	var size int64
	var hash, rev sql.NullString
	if err := a.Store.DB.QueryRow(`SELECT name,type,status,workspace_id,size,content_hash,current_revision_id FROM nodes WHERE id=? AND tenant_id=?`,
		srcID, tenantID).Scan(&name, &typ, &status, &wsID, &size, &hash, &rev); err != nil {
		return "", errString("not found")
	}
	if status != "active" {
		return "", errString("not active")
	}
	newName := name
	if renameIfClash {
		newName = a.uniqueChildName(destParent, name)
	}
	newID := uuid.NewString()
	now := store.Now()
	_, err := a.Store.DB.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,content_hash,current_revision_id,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		newID, tenantID, wsID, destParent, newName, typ, "active", size, hash.String, rev.String, 1, userID, userID, now, now)
	if err != nil {
		return "", err
	}
	if typ == "file" && rev.Valid && rev.String != "" {
		var blob, msg, source string
		var ver int
		var editor string
		_ = a.Store.DB.QueryRow(`SELECT blob_key,version_no,editor_id,message,source FROM revisions WHERE id=?`, rev.String).
			Scan(&blob, &ver, &editor, &msg, &source)
		if blob != "" {
			newRev := uuid.NewString()
			_, _ = a.Store.DB.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
				VALUES(?,?,?,?,?,?,?,?,?)`, newRev, tenantID, newID, blob, 1, userID, "copy", "copy", now)
			_, _ = a.Store.DB.Exec(`UPDATE nodes SET current_revision_id=? WHERE id=?`, newRev, newID)
			_, _ = a.Store.DB.Exec(`UPDATE quotas SET used_bytes=used_bytes+? WHERE workspace_id=? AND tenant_id=?`, size, wsID, tenantID)
		}
	}
	if typ == "folder" {
		rows, err := a.Store.DB.Query(`SELECT id FROM nodes WHERE parent_id=? AND status='active'`, srcID)
		if err != nil {
			return newID, nil
		}
		defer rows.Close()
		var children []string
		for rows.Next() {
			var cid string
			_ = rows.Scan(&cid)
			children = append(children, cid)
		}
		for _, cid := range children {
			if _, err := a.copyNodeRecursive(tenantID, userID, cid, newID, false); err != nil {
				return newID, err
			}
		}
	}
	return newID, nil
}

func (a *App) handleListTrash(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := r.URL.Query().Get("workspace_id")
	if wsID == "" && currentWsFromQuery(r) != "" {
		wsID = currentWsFromQuery(r)
	}
	if wsID == "" {
		writeErr(w, 400, "workspace_id required")
		return
	}
	var n int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, c.UserID).Scan(&n); err != nil || n == 0 {
		if !a.requireTenantAdmin(c) {
			writeErr(w, 403, "forbidden")
			return
		}
	}
	rows, err := a.Store.DB.Query(`
		SELECT n.id,n.name,n.type,n.size,n.updated_at,t.trashed_at,t.purge_at,t.original_parent_id
		FROM nodes n JOIN trash_meta t ON t.node_id=n.id
		WHERE n.tenant_id=? AND n.workspace_id=? AND n.status='trashed'
		ORDER BY t.trashed_at DESC`, c.TenantID, wsID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, typ string
		var size int64
		var updated, trashed, purge, origParent sql.NullString
		_ = rows.Scan(&id, &name, &typ, &size, &updated, &trashed, &purge, &origParent)
		kind := string(filetype.KindFolder)
		if typ != "folder" {
			kind = string(filetype.KindOf(name))
		}
		items = append(items, map[string]any{
			"id": id, "name": name, "type": typ, "size": size, "kind": kind,
			"updated_at": updated.String, "trashed_at": trashed.String, "purge_at": purge.String,
			"original_parent_id": origParent.String,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func currentWsFromQuery(r *http.Request) string { return r.URL.Query().Get("ws") }

func (a *App) purgeNode(tenantID, userID, id string) error {
	perm, _, err := a.effectivePerm(tenantID, userID, id, nil)
	if err != nil || !perm.Allows(PermManage) {
		// trashed nodes: check via workspace membership + manage on original or workspace role
		var wsID string
		_ = a.Store.DB.QueryRow(`SELECT workspace_id FROM nodes WHERE id=? AND tenant_id=?`, id, tenantID).Scan(&wsID)
		var role string
		_ = a.Store.DB.QueryRow(`SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, userID).Scan(&role)
		if !workspaceRolePerm(role).Allows(PermManage) {
			var email string
			_ = a.Store.DB.QueryRow(`SELECT email FROM users WHERE id=?`, userID).Scan(&email)
			if !strings.EqualFold(email, a.Cfg.AdminEmail) {
				return errString("forbidden")
			}
		}
	}
	var status, typ string
	var size int64
	var wsID string
	var hash sql.NullString
	if err := a.Store.DB.QueryRow(`SELECT status,type,size,workspace_id,content_hash FROM nodes WHERE id=? AND tenant_id=?`, id, tenantID).
		Scan(&status, &typ, &size, &wsID, &hash); err != nil {
		return errString("not found")
	}
	if status != "trashed" {
		return errString("not in trash")
	}
	// purge children first if folder
	if typ == "folder" {
		rows, _ := a.Store.DB.Query(`SELECT id FROM nodes WHERE parent_id=?`, id)
		if rows != nil {
			var kids []string
			for rows.Next() {
				var cid string
				_ = rows.Scan(&cid)
				kids = append(kids, cid)
			}
			rows.Close()
			for _, cid := range kids {
				_, _ = a.Store.DB.Exec(`UPDATE nodes SET status='trashed' WHERE id=? AND status='active'`, cid)
				_, _ = a.Store.DB.Exec(`INSERT OR IGNORE INTO trash_meta(node_id,original_parent_id,trashed_at) VALUES(?,?,?)`, cid, id, store.Now())
				_ = a.purgeNode(tenantID, userID, cid)
			}
		}
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM revisions WHERE node_id=?`, id)
	_, _ = a.Store.DB.Exec(`DELETE FROM acl_entries WHERE node_id=?`, id)
	_, _ = a.Store.DB.Exec(`DELETE FROM trash_meta WHERE node_id=?`, id)
	_, _ = a.Store.DB.Exec(`DELETE FROM share_links WHERE node_id=?`, id)
	_, err = a.Store.DB.Exec(`DELETE FROM nodes WHERE id=?`, id)
	if err != nil {
		return err
	}
	if typ == "file" && size > 0 {
		_, _ = a.Store.DB.Exec(`UPDATE quotas SET used_bytes=CASE WHEN used_bytes>=? THEN used_bytes-? ELSE 0 END WHERE workspace_id=? AND tenant_id=?`,
			size, size, wsID, tenantID)
	}
	a.audit(tenantID, userID, "file.purge", "node", id, "")
	return nil
}

func (a *App) handlePurgeNode(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	if err := a.purgeNode(c.TenantID, c.UserID, id); err != nil {
		msg := err.Error()
		if msg == "forbidden" {
			writeErr(w, 403, msg)
			return
		}
		writeErr(w, 400, msg)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleBatchPurge(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 {
		writeErr(w, 400, "ids required")
		return
	}
	var okIDs []string
	var failed []map[string]string
	for _, id := range req.IDs {
		if err := a.purgeNode(c.TenantID, c.UserID, id); err != nil {
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		okIDs = append(okIDs, id)
	}
	writeJSON(w, 200, map[string]any{"purged": okIDs, "failed": failed})
}

func (a *App) handleWorkspaceSearch(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := chiURLParam(r, "wsID")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, 200, map[string]any{"items": []any{}})
		return
	}
	var n int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, c.UserID).Scan(&n); err != nil || n == 0 {
		writeErr(w, 403, "forbidden")
		return
	}
	rows, err := a.Store.DB.Query(`SELECT id,name,type,size,content_hash,updated_at,parent_id FROM nodes
		WHERE tenant_id=? AND workspace_id=? AND status='active' AND name LIKE ? ORDER BY type DESC, name LIMIT 200`,
		c.TenantID, wsID, "%"+q+"%")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	type wsSearchRow struct {
		id, name, typ          string
		size                   int64
		hash, updated, parent  sql.NullString
	}
	var raw []wsSearchRow
	for rows.Next() {
		var it wsSearchRow
		_ = rows.Scan(&it.id, &it.name, &it.typ, &it.size, &it.hash, &it.updated, &it.parent)
		raw = append(raw, it)
	}
	rows.Close()
	var items []map[string]any
	for _, it := range raw {
		perm, _, perr := a.effectivePerm(c.TenantID, c.UserID, it.id, nil)
		if perr != nil || !perm.Allows(PermView) {
			continue
		}
		kind := string(filetype.KindFolder)
		if it.typ != "folder" {
			kind = string(filetype.KindOf(it.name))
		}
		items = append(items, map[string]any{
			"id": it.id, "name": it.name, "type": it.typ, "size": it.size, "kind": kind,
			"content_hash": it.hash.String, "updated_at": it.updated.String, "parent_id": it.parent.String,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items, "q": q})
}

func (a *App) handleListMyBindings(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	rows, err := a.Store.DB.Query(`
		SELECT b.id,b.connector_id,b.directory_username,b.directory_subject,b.bound_at,c.type,c.host
		FROM directory_bindings b JOIN directory_connectors c ON c.id=b.connector_id
		WHERE b.user_id=? AND b.tenant_id=? ORDER BY b.bound_at DESC`, c.UserID, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, cid, user, subj, bound, typ, host string
		_ = rows.Scan(&id, &cid, &user, &subj, &bound, &typ, &host)
		items = append(items, map[string]any{
			"id": id, "connector_id": cid, "directory_username": user, "directory_subject": subj,
			"bound_at": bound, "type": typ, "host": host,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
