package server

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

// 部门授权：把某个部门（可含子部门）以指定角色授予一个空间，部门里的用户自动获得访问权。
//
// 实现方式：授权关系存在 workspace_org_grants；成员关系仍然物化在 workspace_members 里，
// 这样空间列表、权限判断等所有既有逻辑无需改动。workspace_members 上：
//   direct_role  手动设置的角色（NULL 表示没有手动设置）
//   org_role     由部门 / 全体成员授权计算出的角色（多个来源取最高）
//   role         有效角色：有手动设置时以手动设置为准（可调高也可调低），否则取 org_role
// 用户加入/离开部门、授权变更、部门删除后都会重新计算；取消手动设置后恢复为授权角色。

var roleRank = map[string]int{"": 0, "viewer": 1, "editor": 2, "admin": 3, "owner": 4}

func maxRole(a, b string) string {
	if roleRank[b] > roleRank[a] {
		return b
	}
	return a
}

// orgWithDescendants 返回部门及其全部子部门 id。
func (a *App) orgWithDescendants(tenantID, orgID string, children bool) []string {
	out := []string{orgID}
	if !children {
		return out
	}
	rows, err := a.Store.DB.Query(`SELECT id,COALESCE(parent_id,'') FROM org_units WHERE tenant_id=?`, tenantID)
	if err != nil {
		return out
	}
	defer rows.Close()
	kids := map[string][]string{}
	for rows.Next() {
		var id, parent string
		_ = rows.Scan(&id, &parent)
		if parent != "" {
			kids[parent] = append(kids[parent], id)
		}
	}
	seen := map[string]bool{orgID: true}
	queue := []string{orgID}
	for len(queue) > 0 && len(out) < 5000 {
		cur := queue[0]
		queue = queue[1:]
		for _, k := range kids[cur] {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
				queue = append(queue, k)
			}
		}
	}
	return out
}

// everyoneGrantID 是「全体成员」授权在 workspace_org_grants.org_id 中的占位值（不是真实部门）。
// 覆盖租户内所有未停用的账号（含目录账号），新用户登录或被启用后自动获得。
const everyoneGrantID = "__everyone__"

// everyoneGrantName 是「全体成员」在列表与成员来源中显示的名称。
const everyoneGrantName = "全体成员"

type orgGrant struct {
	OrgID, OrgName, Role string
	IncludeChildren      bool
}

func (a *App) loadOrgGrants(wsID string) []orgGrant {
	rows, err := a.Store.DB.Query(`SELECT g.org_id,COALESCE(o.name,''),g.role,g.include_children
		FROM workspace_org_grants g LEFT JOIN org_units o ON o.id=g.org_id WHERE g.workspace_id=? ORDER BY o.name`, wsID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []orgGrant
	for rows.Next() {
		var g orgGrant
		var inc int
		_ = rows.Scan(&g.OrgID, &g.OrgName, &g.Role, &inc)
		g.IncludeChildren = inc == 1
		if g.OrgID == everyoneGrantID {
			g.OrgName = everyoneGrantName
		}
		out = append(out, g)
	}
	return out
}

// everyoneUserIDs 返回租户内所有未停用的账号 id（停用 / 目录中已不存在的账号不计入）。
func (a *App) everyoneUserIDs(tenantID string) []string {
	rows, err := a.Store.DB.Query(`SELECT id FROM users WHERE tenant_id=? AND COALESCE(disabled,0)=0`, tenantID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

// grantUsers 返回某条授权覆盖的全部用户 id。
func (a *App) grantUsers(tenantID string, g orgGrant) []string {
	if g.OrgID == everyoneGrantID {
		return a.everyoneUserIDs(tenantID)
	}
	ids := a.orgWithDescendants(tenantID, g.OrgID, g.IncludeChildren)
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := []any{tenantID}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := a.Store.DB.Query(`SELECT DISTINCT uo.user_id FROM user_org_units uo JOIN users u ON u.id=uo.user_id
		WHERE u.tenant_id=? AND uo.org_unit_id IN (`+ph+`)`, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

// computeOrgRoles 返回 用户→来自部门 / 全体成员授权的最高角色，以及 用户→授予它的来源名列表。
// 不包含「新成员默认角色」：那是兜底来源，由 syncWorkspaceOrgGrants 处理。
func (a *App) computeOrgRoles(tenantID, wsID string) (map[string]string, map[string][]string) {
	desired := map[string]string{}
	via := map[string][]string{}
	for _, g := range a.loadOrgGrants(wsID) {
		for _, uid := range a.grantUsers(tenantID, g) {
			desired[uid] = maxRole(desired[uid], g.Role)
			via[uid] = append(via[uid], g.OrgName)
		}
	}
	return desired, via
}

// defaultRoleOf 返回空间的「新成员默认角色」（规范化后）；个人空间返回空串。
func (a *App) defaultRoleOf(tenantID, wsID string) string {
	var kind, def string
	if err := a.Store.DB.QueryRow(`SELECT kind, COALESCE(default_member_role,'viewer') FROM workspaces WHERE id=? AND tenant_id=?`, wsID, tenantID).Scan(&kind, &def); err != nil || kind == "personal" {
		return ""
	}
	role := normalizeWorkspaceRole(def)
	if role == "" || role == "owner" {
		role = "viewer"
	}
	return role
}

func (a *App) setRootACL(tenantID, wsID, uid, role string) {
	root, _ := a.workspaceRoot(wsID)
	if root == "" {
		return
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM acl_entries WHERE node_id=? AND principal_type='user' AND principal_id=?`, root, uid)
	if role != "" {
		_, _ = a.Store.DB.Exec(`INSERT INTO acl_entries(id,tenant_id,node_id,principal_type,principal_id,permission,created_at) VALUES(?,?,?,?,?,?,?)`,
			uuid.NewString(), tenantID, root, "user", uid, role, store.Now())
	}
}

// syncWorkspaceOrgGrants 按优先级重算某空间每位成员的有效角色：
//  1. 手动设置（direct_role）：最高，可调高也可调低；
//  2. 部门 / 全体成员授权（org_role）：多个来源取最高；
//  3. 新成员默认角色（default_role）：兜底，只给既没有手动设置、也没有授权的成员；改默认角色时跟着变。
//
// 三者都没有的成员移出空间。
func (a *App) syncWorkspaceOrgGrants(tenantID, wsID string) {
	var kind string
	if err := a.Store.DB.QueryRow(`SELECT kind FROM workspaces WHERE id=? AND tenant_id=?`, wsID, tenantID).Scan(&kind); err != nil || kind == "personal" {
		return
	}
	desired, _ := a.computeOrgRoles(tenantID, wsID)
	def := a.defaultRoleOf(tenantID, wsID)
	type row struct {
		uid, role string
		direct    sql.NullString
		org       sql.NullString
		dflt      sql.NullString
	}
	rows, err := a.Store.DB.Query(`SELECT user_id,role,direct_role,org_role,default_role FROM workspace_members WHERE workspace_id=?`, wsID)
	if err != nil {
		return
	}
	var existing []row
	for rows.Next() {
		var r row
		_ = rows.Scan(&r.uid, &r.role, &r.direct, &r.org, &r.dflt)
		existing = append(existing, r)
	}
	rows.Close()
	handled := map[string]bool{}
	for _, r := range existing {
		handled[r.uid] = true
		direct := ""
		if r.direct.Valid {
			direct = r.direct.String
		} else if !r.org.Valid && !r.dflt.Valid {
			direct = r.role // 旧数据：没有来源标记的视为手动设置
		}
		org := desired[r.uid]
		dflt := ""
		if r.dflt.Valid {
			dflt = def // 仍是默认成员：跟随当前默认角色
		}
		eff := direct
		if eff == "" {
			eff = org
		}
		if eff == "" {
			eff = dflt
		}
		if eff == "" {
			_, _ = a.Store.DB.Exec(`DELETE FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, r.uid)
			a.setRootACL(tenantID, wsID, r.uid, "")
			continue
		}
		var dv, ov, fv any
		if direct != "" {
			dv = direct
		}
		if org != "" {
			ov = org
		}
		if dflt != "" {
			fv = dflt
		}
		_, _ = a.Store.DB.Exec(`UPDATE workspace_members SET role=?,direct_role=?,org_role=?,default_role=? WHERE workspace_id=? AND user_id=?`, eff, dv, ov, fv, wsID, r.uid)
		if eff != r.role {
			a.setRootACL(tenantID, wsID, r.uid, eff)
		}
	}
	for uid, role := range desired {
		if handled[uid] || role == "" {
			continue
		}
		_, _ = a.Store.DB.Exec(`INSERT OR IGNORE INTO workspace_members(workspace_id,user_id,role,direct_role,org_role) VALUES(?,?,?,NULL,?)`, wsID, uid, role, role)
		a.setRootACL(tenantID, wsID, uid, role)
	}
}

// syncEveryoneGrants 重算租户内所有设置了「全体成员」授权的空间（用户停用/启用、目录同步后调用）。
func (a *App) syncEveryoneGrants(tenantID string) {
	rows, err := a.Store.DB.Query(`SELECT DISTINCT g.workspace_id FROM workspace_org_grants g
		JOIN workspaces w ON w.id=g.workspace_id WHERE g.org_id=? AND w.tenant_id=?`, everyoneGrantID, tenantID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		a.syncWorkspaceOrgGrants(tenantID, id)
	}
}

// enrollUserIntoEveryoneSpaces 让某个用户加入所有「全体成员」授权的空间（新建账号、登录时调用）。
// 只处理该用户还没有获得授权角色（或授权角色低于全体成员授权）的空间，避免每次登录都全量重算。
func (a *App) enrollUserIntoEveryoneSpaces(tenantID, userID string) {
	rows, err := a.Store.DB.Query(`SELECT g.workspace_id, g.role, COALESCE(m.org_role,'') FROM workspace_org_grants g
		JOIN workspaces w ON w.id=g.workspace_id
		LEFT JOIN workspace_members m ON m.workspace_id=g.workspace_id AND m.user_id=?
		WHERE g.org_id=? AND w.tenant_id=? AND COALESCE(w.enabled,1)=1 AND w.kind<>'personal'`,
		userID, everyoneGrantID, tenantID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id, grantRole, cur string
		_ = rows.Scan(&id, &grantRole, &cur)
		if roleRank[cur] < roleRank[grantRole] {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		a.syncWorkspaceOrgGrants(tenantID, id)
	}
}

// syncAllOrgGrants 重算租户内所有受部门授权影响的空间（用户部门变化、部门删除后调用）。
func (a *App) syncAllOrgGrants(tenantID string) {
	rows, err := a.Store.DB.Query(`
		SELECT DISTINCT w.id FROM workspaces w
		WHERE w.tenant_id=? AND w.kind<>'personal' AND (
		  EXISTS(SELECT 1 FROM workspace_org_grants g WHERE g.workspace_id=w.id)
		  OR EXISTS(SELECT 1 FROM workspace_members m WHERE m.workspace_id=w.id AND m.org_role IS NOT NULL))`, tenantID)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		a.syncWorkspaceOrgGrants(tenantID, id)
	}
}

// setDirectRole 手动新增成员或修改手动角色；手动设置优先于部门授权，返回的有效角色就是所设角色。
func (a *App) setDirectRole(tenantID, wsID, uid, role string) (string, error) {
	var cur string
	var direct, org sql.NullString
	err := a.Store.DB.QueryRow(`SELECT role,direct_role,org_role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, uid).Scan(&cur, &direct, &org)
	eff := role
	if err == sql.ErrNoRows {
		if _, err := a.Store.DB.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role,direct_role,org_role) VALUES(?,?,?,?,NULL)`, wsID, uid, role, role); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	} else {
		var ov any
		if org.Valid {
			ov = org.String
		}
		if _, err := a.Store.DB.Exec(`UPDATE workspace_members SET role=?,direct_role=?,org_role=? WHERE workspace_id=? AND user_id=?`, eff, role, ov, wsID, uid); err != nil {
			return "", err
		}
	}
	a.setRootACL(tenantID, wsID, uid, eff)
	return eff, nil
}

// removeDirectMember 取消某成员的手动设置。
//   - 有部门 / 全体成员授权或默认角色：恢复为对应角色，保留成员身份；返回仍生效的部门来源名；
//   - 没有其他来源：移出空间；
//   - 只有部门 / 全体成员授权、没有手动设置：不做任何改动（由调用方提示去授权里调整）。
func (a *App) removeDirectMember(tenantID, wsID, uid string) (stillVia []string) {
	var direct, org, dflt sql.NullString
	_ = a.Store.DB.QueryRow(`SELECT direct_role,org_role,default_role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, uid).Scan(&direct, &org, &dflt)
	switch {
	case direct.Valid && (org.Valid || dflt.Valid):
		_, _ = a.Store.DB.Exec(`UPDATE workspace_members SET direct_role=NULL WHERE workspace_id=? AND user_id=?`, wsID, uid)
		a.syncWorkspaceOrgGrants(tenantID, wsID)
	case direct.Valid || !org.Valid:
		_, _ = a.Store.DB.Exec(`DELETE FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, uid)
		a.setRootACL(tenantID, wsID, uid, "")
		return nil
	}
	_, via := a.computeOrgRoles(tenantID, wsID)
	return via[uid]
}

// ——— HTTP ———

func (a *App) adminWorkspaceOK(w http.ResponseWriter, r *http.Request) (tenantID, wsID string, ok bool) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return "", "", false
	}
	wsID = chiURLParam(r, "wsID")
	var kind string
	if err := a.Store.DB.QueryRow(`SELECT kind FROM workspaces WHERE id=? AND tenant_id=?`, wsID, c.TenantID).Scan(&kind); err != nil {
		writeErr(w, 404, "not found")
		return "", "", false
	}
	if kind == "personal" {
		writeErr(w, 400, "personal workspace cannot be shared with departments")
		return "", "", false
	}
	return c.TenantID, wsID, true
}

func (a *App) handleListOrgGrants(w http.ResponseWriter, r *http.Request) {
	tenantID, wsID, ok := a.adminWorkspaceOK(w, r)
	if !ok {
		return
	}
	items := []map[string]any{}
	for _, g := range a.loadOrgGrants(wsID) {
		items = append(items, map[string]any{
			"org_id": g.OrgID, "org_name": g.OrgName, "role": g.Role,
			"include_children": g.IncludeChildren, "user_count": len(a.grantUsers(tenantID, g)),
		})
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (a *App) handlePutOrgGrant(w http.ResponseWriter, r *http.Request) {
	tenantID, wsID, ok := a.adminWorkspaceOK(w, r)
	if !ok {
		return
	}
	c := claims(r)
	var req struct {
		OrgID           string `json:"org_id"`
		Role            string `json:"role"`
		IncludeChildren *bool  `json:"include_children"`
	}
	if err := readJSON(r, &req); err != nil || req.OrgID == "" {
		writeErr(w, 400, "org_id required")
		return
	}
	role := normalizeWorkspaceRole(req.Role)
	if role == "" || role == "owner" {
		writeErr(w, 400, "role must be viewer, editor or admin")
		return
	}
	if req.OrgID != everyoneGrantID {
		var n int
		if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM org_units WHERE id=? AND tenant_id=?`, req.OrgID, tenantID).Scan(&n); err != nil || n == 0 {
			writeErr(w, 404, "department not found")
			return
		}
	}
	inc := 1
	if req.IncludeChildren != nil && !*req.IncludeChildren {
		inc = 0
	}
	if req.OrgID == everyoneGrantID {
		inc = 0 // 全体成员没有子部门概念
	}
	if _, err := a.Store.DB.Exec(`INSERT INTO workspace_org_grants(workspace_id,org_id,role,include_children,created_by,created_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(workspace_id,org_id) DO UPDATE SET role=excluded.role,include_children=excluded.include_children`,
		wsID, req.OrgID, role, inc, c.UserID, store.Now()); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	a.syncWorkspaceOrgGrants(tenantID, wsID)
	a.audit(tenantID, c.UserID, "workspace.org_grant", "workspace", wsID, req.OrgID+" "+role)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleDeleteOrgGrant(w http.ResponseWriter, r *http.Request) {
	tenantID, wsID, ok := a.adminWorkspaceOK(w, r)
	if !ok {
		return
	}
	c := claims(r)
	orgID := chiURLParam(r, "orgID")
	_, _ = a.Store.DB.Exec(`DELETE FROM workspace_org_grants WHERE workspace_id=? AND org_id=?`, wsID, orgID)
	a.syncWorkspaceOrgGrants(tenantID, wsID)
	a.audit(tenantID, c.UserID, "workspace.org_grant.remove", "workspace", wsID, orgID)
	writeJSON(w, 200, map[string]any{"ok": true})
}
