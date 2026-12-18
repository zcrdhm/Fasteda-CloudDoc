package server

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"

	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

func (a *App) listWorkspaceItems(tenantID, userID string) ([]map[string]any, error) {
	rows, err := a.Store.DB.Query(`
		SELECT w.id,w.name,w.kind,w.owner_id,w.created_at,
		       COALESCE(w.enabled,1), COALESCE(w.allow_share_links,1), COALESCE(w.default_member_role,'editor'),
		       wm.role, COALESCE(w.storage_id,'default'), COALESCE((SELECT s.name FROM storage_locations s WHERE s.id=w.storage_id),'')
		FROM workspaces w
		JOIN workspace_members wm ON wm.workspace_id=w.id
		WHERE w.tenant_id=? AND wm.user_id=? AND COALESCE(w.enabled,1)=1
		ORDER BY CASE w.kind WHEN 'personal' THEN 0 WHEN 'company' THEN 1 ELSE 2 END, w.created_at`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, name, kind, owner, created, defRole, role, storageID, storageName string
		var enabled, allowShare int
		if err := rows.Scan(&id, &name, &kind, &owner, &created, &enabled, &allowShare, &defRole, &role, &storageID, &storageName); err != nil {
			continue
		}
		root, _ := a.workspaceRoot(id)
		var limit, used, reserved int64
		_ = a.Store.DB.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=?`, id).
			Scan(&limit, &used, &reserved)
		out = append(out, map[string]any{
			"id": id, "name": name, "kind": kind, "owner_id": owner, "created_at": created,
			"enabled": enabled == 1, "allow_share_links": allowShare == 1,
			"default_member_role": defRole, "role": role, "root_id": root,
			"storage_id": storageID, "storage_name": storageName,
			"quota": map[string]any{"limit_bytes": limit, "used_bytes": used, "reserved_bytes": reserved},
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out, nil
}

func (a *App) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	items, err := a.listWorkspaceItems(c.TenantID, c.UserID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) createWorkspaceRecord(tenantID, userID, name, kind, defaultRole string, allowShare bool, enrollAll bool, storageID string) (wsID, rootID string, err error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "team"
	}
	if kind != "personal" && kind != "team" && kind != "company" {
		return "", "", errString("invalid kind")
	}
	if name == "" {
		return "", "", errString("name required")
	}
	def := normalizeWorkspaceRole(defaultRole)
	if def == "" || def == "owner" {
		if kind == "company" {
			def = "viewer"
		} else {
			def = "editor"
		}
	}
	if storageID == "" {
		storageID = a.defaultStorageID(tenantID)
	} else if err := a.checkStorageUsable(tenantID, storageID); err != nil {
		return "", "", err
	}
	wsID = uuid.NewString()
	rootID = uuid.NewString()
	now := store.Now()
	share := 1
	if !allowShare {
		share = 0
	}
	tx, err := a.Store.DB.Begin()
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO workspaces(id,tenant_id,name,kind,owner_id,created_at,enabled,allow_share_links,default_member_role,settings_json,storage_id)
		VALUES(?,?,?,?,?,?,1,?,?,?,?)`, wsID, tenantID, name, kind, userID, now, share, def, `{}`, storageID); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,?)`, wsID, userID, "owner"); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,NULL,?,?,?,?,?,?,?,?,?)`, rootID, tenantID, wsID, "/", "folder", "active", 0, 1, userID, userID, now, now); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO acl_entries(id,tenant_id,node_id,principal_type,principal_id,permission,created_at) VALUES(?,?,?,?,?,?,?)`,
		uuid.NewString(), tenantID, rootID, "user", userID, "owner", now); err != nil {
		return "", "", err
	}
	if _, err := tx.Exec(`INSERT INTO quotas(tenant_id,workspace_id,limit_bytes,used_bytes,reserved_bytes) VALUES(?,?,?,?,?)`,
		tenantID, wsID, a.Cfg.QuotaDefaultBytes, 0, 0); err != nil {
		return "", "", err
	}
	if enrollAll && (kind == "company" || kind == "team") {
		urows, _ := tx.Query(`SELECT id FROM users WHERE tenant_id=? AND id!=?`, tenantID, userID)
		if urows != nil {
			for urows.Next() {
				var uid string
				_ = urows.Scan(&uid)
				// 靠默认角色进入的成员记为 default_role（兜底来源），不是手动设置
				_, _ = tx.Exec(`INSERT OR IGNORE INTO workspace_members(workspace_id,user_id,role,direct_role,org_role,default_role) VALUES(?,?,?,NULL,NULL,?)`, wsID, uid, def, def)
				_, _ = tx.Exec(`INSERT INTO acl_entries(id,tenant_id,node_id,principal_type,principal_id,permission,created_at) VALUES(?,?,?,?,?,?,?)`,
					uuid.NewString(), tenantID, rootID, "user", uid, def, now)
			}
			urows.Close()
		}
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return wsID, rootID, nil
}

func (a *App) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var req struct {
		Name              string `json:"name"`
		Kind              string `json:"kind"`
		DefaultMemberRole string `json:"default_member_role"`
		AllowShareLinks   *bool  `json:"allow_share_links"`
		EnrollAllUsers    *bool  `json:"enroll_all_users"`
		StorageID         string `json:"storage_id"`
	}
	if err := readJSON(r, &req); err != nil || req.Name == "" {
		writeErr(w, 400, "name required")
		return
	}
	kind := req.Kind
	if kind == "" {
		kind = "team"
	}
	if kind == "personal" {
		writeErr(w, 400, "cannot create personal workspace via API")
		return
	}
	if kind == "company" || kind == "team" {
		if !a.requireTenantAdmin(c) {
			writeErr(w, 403, "admin only")
			return
		}
	}
	allowShare := true
	if req.AllowShareLinks != nil {
		allowShare = *req.AllowShareLinks
	}
	enroll := kind == "company"
	if req.EnrollAllUsers != nil {
		enroll = *req.EnrollAllUsers
	}
	wsID, rootID, err := a.createWorkspaceRecord(c.TenantID, c.UserID, req.Name, kind, req.DefaultMemberRole, allowShare, enroll, strings.TrimSpace(req.StorageID))
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	a.audit(c.TenantID, c.UserID, "workspace.create", "workspace", wsID, kind+" storage="+a.Store.WorkspaceStorage(wsID))
	writeJSON(w, 201, map[string]any{"id": wsID, "root_id": rootID, "name": req.Name, "kind": kind, "storage_id": a.Store.WorkspaceStorage(wsID)})
}

func (a *App) handleUpdateWorkspace(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := chiURLParam(r, "wsID")
	if !a.canManageWorkspace(c.TenantID, c.UserID, wsID) {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		Name              *string `json:"name"`
		Enabled           *bool   `json:"enabled"`
		AllowShareLinks   *bool   `json:"allow_share_links"`
		DefaultMemberRole *string `json:"default_member_role"`
		QuotaLimitBytes   *int64  `json:"quota_limit_bytes"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	var kind string
	if err := a.Store.DB.QueryRow(`SELECT kind FROM workspaces WHERE id=? AND tenant_id=?`, wsID, c.TenantID).Scan(&kind); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		_, _ = a.Store.DB.Exec(`UPDATE workspaces SET name=? WHERE id=?`, strings.TrimSpace(*req.Name), wsID)
	}
	if req.Enabled != nil {
		en := 0
		if *req.Enabled {
			en = 1
		}
		if kind == "personal" && en == 0 {
			writeErr(w, 400, "cannot disable personal workspace")
			return
		}
		_, _ = a.Store.DB.Exec(`UPDATE workspaces SET enabled=? WHERE id=?`, en, wsID)
	}
	if req.AllowShareLinks != nil {
		v := 0
		if *req.AllowShareLinks {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE workspaces SET allow_share_links=? WHERE id=?`, v, wsID)
	}
	if req.DefaultMemberRole != nil {
		role := normalizeWorkspaceRole(*req.DefaultMemberRole)
		if role == "" || role == "owner" {
			writeErr(w, 400, "invalid default_member_role")
			return
		}
		_, _ = a.Store.DB.Exec(`UPDATE workspaces SET default_member_role=? WHERE id=?`, role, wsID)
		// 靠默认角色进入的成员跟着变（手动设置和部门 / 全体成员授权不受影响）
		a.syncWorkspaceOrgGrants(c.TenantID, wsID)
	}
	if req.QuotaLimitBytes != nil && *req.QuotaLimitBytes > 0 {
		_, _ = a.Store.DB.Exec(`UPDATE quotas SET limit_bytes=? WHERE workspace_id=? AND tenant_id=?`, *req.QuotaLimitBytes, wsID, c.TenantID)
	}
	a.audit(c.TenantID, c.UserID, "workspace.update", "workspace", wsID, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) canManageWorkspace(tenantID, userID, wsID string) bool {
	var role string
	err := a.Store.DB.QueryRow(`SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, userID).Scan(&role)
	if err == nil && (role == "owner" || role == "admin") {
		return true
	}
	var email, urole string
	_ = a.Store.DB.QueryRow(`SELECT email,COALESCE(role,'user') FROM users WHERE id=? AND tenant_id=?`, userID, tenantID).Scan(&email, &urole)
	return urole == "admin" || strings.EqualFold(email, a.Cfg.AdminEmail)
}

func (a *App) handleListWorkspaceMembers(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := chiURLParam(r, "wsID")
	var n int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, c.UserID).Scan(&n); err != nil || n == 0 {
		if !a.requireTenantAdmin(c) {
			writeErr(w, 403, "forbidden")
			return
		}
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	roleFilter := strings.TrimSpace(r.URL.Query().Get("role"))
	page, pageSize, paged := parsePagination(r)

	var totalAll int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspace_members WHERE workspace_id=?`, wsID).Scan(&totalAll)

	where := `WHERE wm.workspace_id=?`
	args := []any{wsID}
	if q != "" {
		pat := likePattern(q)
		where += ` AND (lower(u.email) LIKE ? ESCAPE '\' OR lower(u.display_name) LIKE ? ESCAPE '\')`
		args = append(args, pat, pat)
	}
	if roleFilter != "" {
		where += ` AND wm.role=?`
		args = append(args, roleFilter)
	}

	var total int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspace_members wm JOIN users u ON u.id=wm.user_id `+where, args...).Scan(&total); err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	sqlStr := `SELECT wm.user_id, wm.role, u.email, u.display_name, wm.direct_role, wm.org_role, wm.default_role
		FROM workspace_members wm JOIN users u ON u.id=wm.user_id ` + where +
		` ORDER BY CASE wm.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 WHEN 'editor' THEN 2 ELSE 3 END, u.email`
	qArgs := append([]any{}, args...)
	totalPages := 1
	outPageSize := total
	if paged {
		totalPages = (total + pageSize - 1) / pageSize
		outPageSize = pageSize
		sqlStr += ` LIMIT ? OFFSET ?`
		qArgs = append(qArgs, pageSize, (page-1)*pageSize)
	} else if total == 0 {
		totalPages = 0
	}

	rows, err := a.Store.DB.Query(sqlStr, qArgs...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	_, via := a.computeOrgRoles(c.TenantID, wsID)
	var items []map[string]any
	for rows.Next() {
		var uid, role, email, name string
		var direct, org, dflt sql.NullString
		_ = rows.Scan(&uid, &role, &email, &name, &direct, &org, &dflt)
		depts := via[uid]
		if depts == nil {
			depts = []string{}
		}
		// restore_role：取消手动设置后会恢复成的角色（授权角色优先，其次默认角色）
		restore := org.String
		if restore == "" {
			restore = dflt.String
		}
		items = append(items, map[string]any{
			"user_id": uid, "role": role, "email": email, "display_name": name,
			// direct：可以直接移除（手动设置，或只靠默认角色进入的成员）
			"direct": direct.Valid || (!org.Valid),
			// manual：有手动设置，覆盖了授权 / 默认角色
			"manual": direct.Valid, "org_role": org.String, "default_role": dflt.String, "restore_role": restore,
			"departments": depts,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{
		"items": items, "total": total, "total_all": totalAll,
		"page": page, "page_size": outPageSize, "total_pages": totalPages,
	})
}

func (a *App) handleInviteMember(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := chiURLParam(r, "wsID")
	if !a.canManageWorkspace(c.TenantID, c.UserID, wsID) {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		Email  string `json:"email"`
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	role := normalizeWorkspaceRole(req.Role)
	if role == "" {
		role = "editor"
	}
	if role == "owner" {
		writeErr(w, 400, "cannot assign owner via invite")
		return
	}
	var uid, tid string
	var err error
	if req.UserID != "" {
		err = a.Store.DB.QueryRow(`SELECT id,tenant_id FROM users WHERE id=?`, req.UserID).Scan(&uid, &tid)
	} else {
		err = a.Store.DB.QueryRow(`SELECT id,tenant_id FROM users WHERE tenant_id=? AND lower(email)=lower(?)`, c.TenantID, strings.TrimSpace(req.Email)).Scan(&uid, &tid)
	}
	if err != nil || tid != c.TenantID {
		writeErr(w, 404, "user not found in tenant")
		return
	}
	if _, err := a.setDirectRole(c.TenantID, wsID, uid, role); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var wsName, actorName string
	_ = a.Store.DB.QueryRow(`SELECT name FROM workspaces WHERE id=?`, wsID).Scan(&wsName)
	_ = a.Store.DB.QueryRow(`SELECT display_name FROM users WHERE id=?`, c.UserID).Scan(&actorName)
	a.notifyUser(c.TenantID, uid, "workspace.invite", "加入空间邀请",
		actorName+" 邀请你加入空间「"+wsName+"」（角色 "+role+"）", "workspace", wsID, c.UserID)
	a.audit(c.TenantID, c.UserID, "workspace.member.add", "workspace", wsID, uid)
	writeJSON(w, 200, map[string]any{"ok": true, "user_id": uid, "role": role})
}

func (a *App) handleRemoveWorkspaceMember(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := chiURLParam(r, "wsID")
	uid := chiURLParam(r, "userID")
	if !a.canManageWorkspace(c.TenantID, c.UserID, wsID) {
		writeErr(w, 403, "forbidden")
		return
	}
	var role, kind string
	_ = a.Store.DB.QueryRow(`SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, uid).Scan(&role)
	_ = a.Store.DB.QueryRow(`SELECT kind FROM workspaces WHERE id=?`, wsID).Scan(&kind)
	if role == "owner" {
		writeErr(w, 400, "cannot remove owner")
		return
	}
	if kind == "personal" {
		writeErr(w, 400, "cannot modify personal workspace membership")
		return
	}
	via := a.removeDirectMember(c.TenantID, wsID, uid)
	a.audit(c.TenantID, c.UserID, "workspace.member.remove", "workspace", wsID, uid)
	writeJSON(w, 200, map[string]any{"ok": true, "still_via_departments": via})
}

func (a *App) handleListTenantUsers(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	status := strings.TrimSpace(r.URL.Query().Get("status")) // active | disabled
	source := strings.TrimSpace(r.URL.Query().Get("source")) // local | directory | ad | freeipa
	page, pageSize, paged := parsePagination(r)

	var totalAll int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM users WHERE tenant_id=?`, c.TenantID).Scan(&totalAll)

	where := `WHERE tenant_id=?`
	args := []any{c.TenantID}
	if q != "" {
		pat := likePattern(q)
		where += ` AND (lower(email) LIKE ? ESCAPE '\' OR lower(display_name) LIKE ? ESCAPE '\')`
		args = append(args, pat, pat)
	}
	switch status {
	case "active":
		where += ` AND COALESCE(disabled,0)=0`
	case "disabled":
		where += ` AND COALESCE(disabled,0)=1`
	}
	switch source {
	case "local":
		where += ` AND NOT EXISTS (SELECT 1 FROM directory_bindings b WHERE b.user_id=users.id)`
	case "directory":
		where += ` AND EXISTS (SELECT 1 FROM directory_bindings b WHERE b.user_id=users.id)`
	case "ad":
		where += ` AND EXISTS (SELECT 1 FROM directory_bindings b JOIN directory_connectors c ON c.id=b.connector_id WHERE b.user_id=users.id AND c.type!='freeipa')`
	case "freeipa":
		where += ` AND EXISTS (SELECT 1 FROM directory_bindings b JOIN directory_connectors c ON c.id=b.connector_id WHERE b.user_id=users.id AND c.type='freeipa')`
	}

	var total int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM users `+where, args...).Scan(&total); err != nil {
		writeErr(w, 500, err.Error())
		return
	}

	sqlStr := `SELECT id,email,display_name,created_at,COALESCE(disabled,0),
		COALESCE((SELECT group_concat(CASE c.type WHEN 'freeipa' THEN 'FreeIPA' ELSE 'AD' END,'/') FROM directory_bindings b JOIN directory_connectors c ON c.id=b.connector_id WHERE b.user_id=users.id),'')
		FROM users ` + where + ` ORDER BY email`
	qArgs := append([]any{}, args...)
	totalPages := 1
	outPageSize := total
	if paged {
		totalPages = (total + pageSize - 1) / pageSize
		outPageSize = pageSize
		sqlStr += ` LIMIT ? OFFSET ?`
		qArgs = append(qArgs, pageSize, (page-1)*pageSize)
	} else if total == 0 {
		totalPages = 0
	}

	rows, err := a.Store.DB.Query(sqlStr, qArgs...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, email, name, created, dirSrc string
		var disabled int
		_ = rows.Scan(&id, &email, &name, &created, &disabled, &dirSrc)
		items = append(items, map[string]any{"id": id, "email": email, "display_name": name, "created_at": created, "disabled": disabled == 1, "directory": dirSrc})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{
		"items": items, "total": total, "total_all": totalAll,
		"page": page, "page_size": outPageSize, "total_pages": totalPages,
	})
}

func (a *App) handleAdminQuotas(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	rows, err := a.Store.DB.Query(`
		SELECT w.id,w.name,w.kind,q.limit_bytes,q.used_bytes,q.reserved_bytes,
		       COALESCE((SELECT s.name FROM storage_locations s WHERE s.id=w.storage_id),'')
		FROM workspaces w JOIN quotas q ON q.workspace_id=w.id
		WHERE w.tenant_id=? ORDER BY w.kind,w.name`, c.TenantID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, kind, storageName string
		var limit, used, reserved int64
		_ = rows.Scan(&id, &name, &kind, &limit, &used, &reserved, &storageName)
		items = append(items, map[string]any{
			"workspace_id": id, "name": name, "kind": kind, "storage_name": storageName,
			"limit_bytes": limit, "used_bytes": used, "reserved_bytes": reserved,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// ensurePersonalAndCompany visibility helpers used by /me
func (a *App) ensureUserPersonalWorkspace(tenantID, userID string) {
	var n int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspaces w JOIN workspace_members wm ON wm.workspace_id=w.id
		WHERE w.tenant_id=? AND wm.user_id=? AND w.kind='personal'`, tenantID, userID).Scan(&n)
	if n > 0 {
		return
	}
	_, _, _ = a.createWorkspaceRecord(tenantID, userID, "我的文件", "personal", "owner", true, false, "")
}

func (a *App) enrollUserIntoCompanySpaces(tenantID, userID string) {
	rows, err := a.Store.DB.Query(`SELECT id, COALESCE(default_member_role,'viewer') FROM workspaces WHERE tenant_id=? AND kind='company' AND COALESCE(enabled,1)=1`, tenantID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var wsID, def string
		_ = rows.Scan(&wsID, &def)
		role := normalizeWorkspaceRole(def)
		if role == "" || role == "owner" {
			role = "viewer"
		}
		// 靠默认角色进入记为 default_role（兜底）；若用户还有部门 / 全体成员授权，sync 会把角色抬到授权角色
		res, _ := a.Store.DB.Exec(`INSERT OR IGNORE INTO workspace_members(workspace_id,user_id,role,direct_role,org_role,default_role) VALUES(?,?,?,NULL,NULL,?)`, wsID, userID, role, role)
		if n, _ := res.RowsAffected(); n > 0 {
			a.syncWorkspaceOrgGrants(tenantID, wsID)
		}
	}
}

var _ = sql.ErrNoRows

// handleBatchMembers 批量修改成员角色或批量移除成员（单个修改也走这里，传一个 user_id）。
// body: {action: "set_role"|"remove", user_ids: [...], role?: "viewer"|"editor"|"admin"}
func (a *App) handleBatchMembers(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := chiURLParam(r, "wsID")
	if !a.canManageWorkspace(c.TenantID, c.UserID, wsID) {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		Action  string   `json:"action"`
		UserIDs []string `json:"user_ids"`
		Role    string   `json:"role"`
	}
	if err := readJSON(r, &req); err != nil || len(req.UserIDs) == 0 {
		writeErr(w, 400, "user_ids required")
		return
	}
	if len(req.UserIDs) > 500 {
		writeErr(w, 400, "too many users")
		return
	}
	var kind string
	if err := a.Store.DB.QueryRow(`SELECT kind FROM workspaces WHERE id=? AND tenant_id=?`, wsID, c.TenantID).Scan(&kind); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if kind == "personal" {
		writeErr(w, 400, "cannot modify personal workspace membership")
		return
	}
	role := normalizeWorkspaceRole(req.Role)
	switch req.Action {
	case "set_role":
		if role == "" || role == "owner" {
			writeErr(w, 400, "role must be viewer, editor or admin")
			return
		}
	case "remove":
	default:
		writeErr(w, 400, "action must be set_role or remove")
		return
	}
	done, reverted := 0, 0
	skipped := []map[string]string{}
	seen := map[string]bool{}
	for _, uid := range req.UserIDs {
		if seen[uid] {
			continue
		}
		seen[uid] = true
		var cur string
		if err := a.Store.DB.QueryRow(`SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, uid).Scan(&cur); err != nil {
			skipped = append(skipped, map[string]string{"user_id": uid, "reason": "不是该空间成员"})
			continue
		}
		if cur == "owner" {
			skipped = append(skipped, map[string]string{"user_id": uid, "reason": "所有者不可修改或移除"})
			continue
		}
		if req.Action == "remove" {
			var dr, or, df sql.NullString
			_ = a.Store.DB.QueryRow(`SELECT direct_role,org_role,default_role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, uid).Scan(&dr, &or, &df)
			if !dr.Valid && or.Valid {
				// 只靠部门 / 全体成员授权进入：不能直接移除，需要在授权里调整
				_, via := a.computeOrgRoles(c.TenantID, wsID)
				skipped = append(skipped, map[string]string{"user_id": uid, "reason": "该成员的权限来自授权「" + strings.Join(via[uid], "、") + "」，请在「部门授权」中调整，或先给他手动设置一个角色"})
				continue
			}
			if dr.Valid && (or.Valid || df.Valid) {
				reverted++ // 取消手动设置后恢复为授权 / 默认角色，成员保留
			}
			_ = a.removeDirectMember(c.TenantID, wsID, uid)
		} else {
			// 手动设置优先于部门授权，可调高也可调低。
			if _, err := a.setDirectRole(c.TenantID, wsID, uid, role); err != nil {
				skipped = append(skipped, map[string]string{"user_id": uid, "reason": err.Error()})
				continue
			}
		}
		done++
	}
	a.audit(c.TenantID, c.UserID, "workspace.member.batch."+req.Action, "workspace", wsID, role+" n="+strconv.Itoa(done))
	writeJSON(w, 200, map[string]any{"ok": true, "done": done, "reverted": reverted, "skipped": skipped})
}
