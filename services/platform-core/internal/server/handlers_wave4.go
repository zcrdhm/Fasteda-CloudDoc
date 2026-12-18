package server

import (
	"database/sql"
	"net/http"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

func (a *App) notifyUser(tenantID, userID, kind, title, body, resType, resID, actorID string) {
	if userID == "" || userID == actorID || strings.HasPrefix(userID, "share:") {
		return
	}
	_, _ = a.Store.DB.Exec(`INSERT INTO notifications(id,tenant_id,user_id,kind,title,body,resource_type,resource_id,actor_id,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		uuid.NewString(), tenantID, userID, kind, title, body, resType, resID, actorID, store.Now())
}

func (a *App) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	unreadOnly := r.URL.Query().Get("unread") == "1"
	q := `SELECT id,kind,title,body,resource_type,resource_id,actor_id,read_at,created_at
		FROM notifications WHERE user_id=? AND tenant_id=?`
	if unreadOnly {
		q += ` AND read_at IS NULL`
	}
	q += ` ORDER BY created_at DESC LIMIT 100`
	rows, err := a.Store.DB.Query(q, c.UserID, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, kind, title, created string
		var body, resType, resID, actor, readAt sql.NullString
		_ = rows.Scan(&id, &kind, &title, &body, &resType, &resID, &actor, &readAt, &created)
		items = append(items, map[string]any{
			"id": id, "kind": kind, "title": title, "body": body.String,
			"resource_type": resType.String, "resource_id": resID.String,
			"actor_id": actor.String, "read": readAt.Valid, "created_at": created,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	var unread int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM notifications WHERE user_id=? AND tenant_id=? AND read_at IS NULL`,
		c.UserID, c.TenantID).Scan(&unread)
	writeJSON(w, 200, map[string]any{"items": items, "unread": unread})
}

func (a *App) handleMarkNotificationsRead(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		IDs     []string `json:"ids"`
		All     bool     `json:"all"`
		MarkAll bool     `json:"mark_all"`
	}
	_ = readJSON(r, &req)
	now := store.Now()
	if req.All || req.MarkAll {
		_, _ = a.Store.DB.Exec(`UPDATE notifications SET read_at=? WHERE user_id=? AND tenant_id=? AND read_at IS NULL`,
			now, c.UserID, c.TenantID)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	for _, id := range req.IDs {
		_, _ = a.Store.DB.Exec(`UPDATE notifications SET read_at=? WHERE id=? AND user_id=? AND tenant_id=?`,
			now, id, c.UserID, c.TenantID)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleUpdateMe(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		DisplayName     *string `json:"display_name"`
		CurrentPassword string  `json:"current_password"`
		NewPassword     string  `json:"new_password"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if req.DisplayName != nil {
		name := strings.TrimSpace(*req.DisplayName)
		if name == "" {
			writeErr(w, 400, "display_name required")
			return
		}
		_, _ = a.Store.DB.Exec(`UPDATE users SET display_name=? WHERE id=? AND tenant_id=?`, name, c.UserID, c.TenantID)
	}
	if req.NewPassword != "" {
		if len(req.NewPassword) < 6 {
			writeErr(w, 400, "password too short")
			return
		}
		var hash string
		err := a.Store.DB.QueryRow(`SELECT password_hash FROM users WHERE id=?`, c.UserID).Scan(&hash)
		if err != nil || !authutil.CheckPassword(hash, req.CurrentPassword) {
			writeErr(w, 401, "current password incorrect")
			return
		}
		nh, err := authutil.HashPassword(req.NewPassword)
		if err != nil {
			writeErr(w, 500, "hash failed")
			return
		}
		_, _ = a.Store.DB.Exec(`UPDATE users SET password_hash=? WHERE id=?`, nh, c.UserID)
		_, _ = a.Store.DB.Exec(`DELETE FROM sessions WHERE user_id=?`, c.UserID)
		a.audit(c.TenantID, c.UserID, "auth.password_change", "user", c.UserID, "")
	}
	var email, name string
	_ = a.Store.DB.QueryRow(`SELECT email,display_name FROM users WHERE id=?`, c.UserID).Scan(&email, &name)
	writeJSON(w, 200, map[string]any{"ok": true, "email": email, "display_name": name})
}

func (a *App) restoreTrashNode(tenantID, userID, id string) (map[string]any, error) {
	var parent sql.NullString
	var name, wsID, status string
	err := a.Store.DB.QueryRow(`SELECT t.original_parent_id, n.name, n.workspace_id, n.status FROM trash_meta t JOIN nodes n ON n.id=t.node_id WHERE t.node_id=? AND n.tenant_id=?`, id, tenantID).
		Scan(&parent, &name, &wsID, &status)
	if err != nil {
		return nil, errString("not in trash")
	}
	if status != "trashed" {
		return nil, errString("not in trash")
	}
	var role string
	_ = a.Store.DB.QueryRow(`SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, userID).Scan(&role)
	c := &authutil.Claims{TenantID: tenantID, UserID: userID}
	if !workspaceRolePerm(role).Allows(PermEdit) && !a.requireTenantAdmin(c) {
		return nil, errString("forbidden")
	}
	dest := parent.String
	if dest == "" {
		root, _ := a.workspaceRoot(wsID)
		dest = root
	}
	var destStatus string
	_ = a.Store.DB.QueryRow(`SELECT status FROM nodes WHERE id=?`, dest).Scan(&destStatus)
	if destStatus != "active" {
		root, _ := a.workspaceRoot(wsID)
		dest = root
	}
	restoredName := a.uniqueChildName(dest, name)
	_, err = a.Store.DB.Exec(`UPDATE nodes SET status='active', parent_id=?, name=?, updated_at=?, updated_by=? WHERE id=?`,
		dest, restoredName, store.Now(), userID, id)
	if err != nil {
		return nil, errString("restore conflict")
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM trash_meta WHERE node_id=?`, id)
	a.audit(tenantID, userID, "file.restore", "node", id, restoredName)
	return map[string]any{"id": id, "name": restoredName, "parent_id": dest}, nil
}

func (a *App) handleBatchRestore(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := readJSON(r, &req); err != nil || len(req.IDs) == 0 {
		writeErr(w, 400, "ids required")
		return
	}
	var restored []map[string]any
	var failed []map[string]string
	for _, id := range req.IDs {
		item, err := a.restoreTrashNode(c.TenantID, c.UserID, id)
		if err != nil {
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		restored = append(restored, item)
	}
	writeJSON(w, 200, map[string]any{"restored": restored, "failed": failed})
}

func (a *App) handleUpdateShare(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	sid := chiURLParam(r, "shareID")
	var nodeID, createdBy string
	var revoked int
	err := a.Store.DB.QueryRow(`SELECT node_id,created_by,revoked FROM share_links WHERE id=? AND tenant_id=?`, sid, c.TenantID).
		Scan(&nodeID, &createdBy, &revoked)
	if err != nil || revoked == 1 {
		writeErr(w, 404, "not found")
		return
	}
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, nodeID, nil)
	if err != nil || (!perm.Allows(PermManage) && createdBy != c.UserID) {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		Permission    *string `json:"permission"`
		Password      *string `json:"password"`
		ClearPassword bool    `json:"clear_password"`
		ExpireHours   *int    `json:"expire_hours"`
		ClearExpire   bool    `json:"clear_expire"`
		MaxVisits     *int    `json:"max_visits"`
		ClearMax      bool    `json:"clear_max_visits"`
		AllowDownload *bool   `json:"allow_download"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if req.Permission != nil {
		p := *req.Permission
		if p != "view" && p != "edit" {
			writeErr(w, 400, "permission must be view or edit")
			return
		}
		_, _ = a.Store.DB.Exec(`UPDATE share_links SET permission=? WHERE id=?`, p, sid)
	}
	if req.ClearPassword {
		_, _ = a.Store.DB.Exec(`UPDATE share_links SET password_hash=NULL WHERE id=?`, sid)
	} else if req.Password != nil {
		if *req.Password == "" {
			_, _ = a.Store.DB.Exec(`UPDATE share_links SET password_hash=NULL WHERE id=?`, sid)
		} else {
			h, _ := authutil.HashPassword(*req.Password)
			_, _ = a.Store.DB.Exec(`UPDATE share_links SET password_hash=? WHERE id=?`, h, sid)
		}
	}
	if req.ClearExpire {
		_, _ = a.Store.DB.Exec(`UPDATE share_links SET expire_at=NULL WHERE id=?`, sid)
	} else if req.ExpireHours != nil {
		if *req.ExpireHours <= 0 {
			_, _ = a.Store.DB.Exec(`UPDATE share_links SET expire_at=NULL WHERE id=?`, sid)
		} else {
			exp := time.Now().Add(time.Duration(*req.ExpireHours) * time.Hour).UTC().Format(time.RFC3339Nano)
			_, _ = a.Store.DB.Exec(`UPDATE share_links SET expire_at=? WHERE id=?`, exp, sid)
		}
	}
	if req.ClearMax {
		_, _ = a.Store.DB.Exec(`UPDATE share_links SET max_visits=NULL WHERE id=?`, sid)
	} else if req.MaxVisits != nil {
		_, _ = a.Store.DB.Exec(`UPDATE share_links SET max_visits=? WHERE id=?`, *req.MaxVisits, sid)
	}
	if req.AllowDownload != nil {
		v := 0
		if *req.AllowDownload {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE share_links SET allow_download=? WHERE id=?`, v, sid)
	}
	a.audit(c.TenantID, c.UserID, "share.update", "share", sid, nodeID)
	writeJSON(w, 200, map[string]any{"ok": true, "id": sid})
}
