package server

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

// maxOrgLevels 部门树最大层级：顶级部门为第 1 级，最多 5 级（即最多 4 层子部门）。
const maxOrgLevels = 5

type orgRow struct {
	ID, Name, Parent string
}

// loadOrgTree 读取租户的全部部门，返回 id→行 与 父→子 映射。
func (a *App) loadOrgTree(tenantID string) (map[string]*orgRow, map[string][]string) {
	byID := map[string]*orgRow{}
	kids := map[string][]string{}
	rows, err := a.Store.DB.Query(`SELECT id,name,COALESCE(parent_id,'') FROM org_units WHERE tenant_id=? ORDER BY name`, tenantID)
	if err != nil {
		return byID, kids
	}
	defer rows.Close()
	for rows.Next() {
		o := &orgRow{}
		_ = rows.Scan(&o.ID, &o.Name, &o.Parent)
		byID[o.ID] = o
	}
	for id, o := range byID {
		if o.Parent != "" {
			if _, ok := byID[o.Parent]; ok {
				kids[o.Parent] = append(kids[o.Parent], id)
			}
		}
	}
	return byID, kids
}

// orgDepth 返回部门所在层级（顶级=1）；有环或层级异常时返回很大的值。
func orgDepth(byID map[string]*orgRow, id string) int {
	d := 0
	for cur := id; cur != ""; d++ {
		o, ok := byID[cur]
		if !ok {
			break
		}
		if d > 50 {
			return 1000
		}
		cur = o.Parent
	}
	return d
}

// orgHeight 返回以 id 为根的子树高度（叶子=1）。
func orgHeight(kids map[string][]string, id string, guard int) int {
	if guard > 50 {
		return 1000
	}
	h := 0
	for _, k := range kids[id] {
		if x := orgHeight(kids, k, guard+1); x > h {
			h = x
		}
	}
	return h + 1
}

func orgInSubtree(kids map[string][]string, root, target string) bool {
	if root == target {
		return true
	}
	for _, k := range kids[root] {
		if orgInSubtree(kids, k, target) {
			return true
		}
	}
	return false
}

func orgSiblingExists(byID map[string]*orgRow, parent, name, exceptID string) bool {
	for id, o := range byID {
		if id != exceptID && o.Parent == parent && strings.EqualFold(o.Name, name) {
			return true
		}
	}
	return false
}

func validOrgName(name string) string {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "name required"
	case strings.ContainsAny(name, "/\\"):
		return "部门名称不能包含 / 或 \\"
	case len([]rune(name)) > 64:
		return "部门名称过长（最多 64 个字符）"
	}
	return ""
}

func (a *App) handleListOrgUnits(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	byID, kids := a.loadOrgTree(c.TenantID)
	// 直属成员、含子部门的去重成员数
	direct := map[string]map[string]bool{}
	rows, err := a.Store.DB.Query(`SELECT uo.org_unit_id,uo.user_id FROM user_org_units uo JOIN users u ON u.id=uo.user_id WHERE u.tenant_id=?`, c.TenantID)
	if err == nil {
		for rows.Next() {
			var oid, uid string
			_ = rows.Scan(&oid, &uid)
			if direct[oid] == nil {
				direct[oid] = map[string]bool{}
			}
			direct[oid][uid] = true
		}
		rows.Close()
	}
	var collect func(id string, into map[string]bool, guard int)
	collect = func(id string, into map[string]bool, guard int) {
		if guard > 50 {
			return
		}
		for u := range direct[id] {
			into[u] = true
		}
		for _, k := range kids[id] {
			collect(k, into, guard+1)
		}
	}
	created := map[string]string{}
	if rs, err := a.Store.DB.Query(`SELECT id,created_at FROM org_units WHERE tenant_id=?`, c.TenantID); err == nil {
		for rs.Next() {
			var id, at string
			_ = rs.Scan(&id, &at)
			created[id] = at
		}
		rs.Close()
	}
	items := []map[string]any{}
	for id, o := range byID {
		all := map[string]bool{}
		collect(id, all, 0)
		items = append(items, map[string]any{
			"id": id, "name": o.Name, "parent_id": o.Parent, "created_at": created[id],
			"member_count": len(direct[id]), "total_count": len(all),
			"level": orgDepth(byID, id), "height": orgHeight(kids, id, 0), "child_count": len(kids[id]),
		})
	}
	writeJSON(w, 200, map[string]any{"items": items, "max_levels": maxOrgLevels})
}

func (a *App) handleCreateOrgUnit(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	var req struct {
		Name     string `json:"name"`
		ParentID string `json:"parent_id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	if msg := validOrgName(req.Name); msg != "" {
		writeErr(w, 400, msg)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	byID, _ := a.loadOrgTree(c.TenantID)
	if req.ParentID != "" {
		if _, ok := byID[req.ParentID]; !ok {
			writeErr(w, 400, "上级部门不存在")
			return
		}
		if orgDepth(byID, req.ParentID)+1 > maxOrgLevels {
			writeErr(w, 400, "部门最多支持 5 级，不能在该部门下再建子部门")
			return
		}
	}
	if orgSiblingExists(byID, req.ParentID, req.Name, "") {
		writeErr(w, 409, "同一上级下已有同名部门")
		return
	}
	id := uuid.NewString()
	var parent any
	if req.ParentID != "" {
		parent = req.ParentID
	}
	if _, err := a.Store.DB.Exec(`INSERT INTO org_units(id,tenant_id,name,parent_id,created_at) VALUES(?,?,?,?,?)`,
		id, c.TenantID, req.Name, parent, store.Now()); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, map[string]any{"id": id, "name": req.Name, "parent_id": req.ParentID})
}

// handleUpdateOrgUnit 重命名部门 / 移动到其他上级（parent_id=""表示移为顶级）。
func (a *App) handleUpdateOrgUnit(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "orgID")
	var req struct {
		Name     *string `json:"name"`
		ParentID *string `json:"parent_id"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	byID, kids := a.loadOrgTree(c.TenantID)
	cur, ok := byID[id]
	if !ok {
		writeErr(w, 404, "not found")
		return
	}
	name, parent := cur.Name, cur.Parent
	if req.Name != nil {
		if msg := validOrgName(*req.Name); msg != "" {
			writeErr(w, 400, msg)
			return
		}
		name = strings.TrimSpace(*req.Name)
	}
	if req.ParentID != nil {
		parent = *req.ParentID
	}
	if parent != "" {
		if _, ok := byID[parent]; !ok {
			writeErr(w, 400, "上级部门不存在")
			return
		}
		if orgInSubtree(kids, id, parent) {
			writeErr(w, 400, "不能把部门移动到它自己或它的子部门下")
			return
		}
		if orgDepth(byID, parent)+orgHeight(kids, id, 0) > maxOrgLevels {
			writeErr(w, 400, "移动后层级会超过 5 级")
			return
		}
	}
	if orgSiblingExists(byID, parent, name, id) {
		writeErr(w, 409, "同一上级下已有同名部门")
		return
	}
	var p any
	if parent != "" {
		p = parent
	}
	if _, err := a.Store.DB.Exec(`UPDATE org_units SET name=?,parent_id=? WHERE id=? AND tenant_id=?`, name, p, id, c.TenantID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if parent != cur.Parent {
		a.syncAllOrgGrants(c.TenantID) // 层级变化会影响「含子部门」的授权范围
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) handleDeleteOrgUnit(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	id := chiURLParam(r, "orgID")
	byID, kids := a.loadOrgTree(c.TenantID)
	if _, ok := byID[id]; !ok {
		writeErr(w, 404, "not found")
		return
	}
	if len(kids[id]) > 0 {
		writeErr(w, 409, "该部门下还有子部门，请先删除或移动子部门")
		return
	}
	_, _ = a.Store.DB.Exec(`DELETE FROM user_org_units WHERE org_unit_id=?`, id)
	_, _ = a.Store.DB.Exec(`DELETE FROM org_units WHERE id=? AND tenant_id=?`, id, c.TenantID)
	_, _ = a.Store.DB.Exec(`DELETE FROM workspace_org_grants WHERE org_id=?`, id)
	a.syncAllOrgGrants(c.TenantID)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleOrgUnitMembers 部门成员；recursive=1 时包含所有子部门的成员（direct 标记是否直属）。
func (a *App) handleOrgUnitMembers(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	oid := chiURLParam(r, "orgID")
	byID, _ := a.loadOrgTree(c.TenantID)
	if _, ok := byID[oid]; !ok {
		writeErr(w, 404, "not found")
		return
	}
	ids := a.orgWithDescendants(c.TenantID, oid, r.URL.Query().Get("recursive") == "1")
	items := []map[string]any{}
	seen := map[string]int{}
	for _, org := range ids {
		rows, err := a.Store.DB.Query(`
			SELECT u.id,u.email,u.display_name,COALESCE(u.disabled,0),
			  COALESCE((SELECT group_concat(o2.name,'、') FROM user_org_units x JOIN org_units o2 ON o2.id=x.org_unit_id WHERE x.user_id=u.id AND x.org_unit_id<>uo.org_unit_id),'')
			FROM user_org_units uo JOIN users u ON u.id=uo.user_id
			WHERE uo.org_unit_id=? AND u.tenant_id=? ORDER BY u.email`, org, c.TenantID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		for rows.Next() {
			var id, email, name, others string
			var disabled int
			_ = rows.Scan(&id, &email, &name, &disabled, &others)
			if i, dup := seen[id]; dup { // 同时在多个子部门：合并来源
				if org == oid {
					items[i]["direct"] = true
				}
				continue
			}
			seen[id] = len(items)
			items = append(items, map[string]any{"id": id, "email": email, "display_name": name, "disabled": disabled != 0,
				"other_departments": others, "direct": org == oid, "org_name": byID[org].Name})
		}
		rows.Close()
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// ensureDepartmentPath 按「研发部/前端组」形式的路径逐级查找或创建部门，返回末级部门 ID（最多 5 级）。
func (a *App) ensureDepartmentPath(tenantID, path string) string {
	var segs []string
	for _, s := range strings.Split(path, "/") {
		if s = strings.TrimSpace(s); s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return ""
	}
	if len(segs) > maxOrgLevels {
		segs = segs[:maxOrgLevels]
	}
	parent := ""
	for i, name := range segs {
		var id string
		var err error
		if parent == "" {
			// 顶级：优先匹配顶级同名部门；单段旧数据兼容——任意同名部门
			err = a.Store.DB.QueryRow(`SELECT id FROM org_units WHERE tenant_id=? AND name=? AND (parent_id IS NULL OR parent_id='')`, tenantID, name).Scan(&id)
			if err == sql.ErrNoRows && len(segs) == 1 {
				err = a.Store.DB.QueryRow(`SELECT id FROM org_units WHERE tenant_id=? AND name=? ORDER BY created_at LIMIT 1`, tenantID, name).Scan(&id)
			}
		} else {
			err = a.Store.DB.QueryRow(`SELECT id FROM org_units WHERE tenant_id=? AND name=? AND parent_id=?`, tenantID, name, parent).Scan(&id)
		}
		if err != nil {
			id = uuid.NewString()
			var p any
			if parent != "" {
				p = parent
			}
			if _, e := a.Store.DB.Exec(`INSERT INTO org_units(id,tenant_id,name,parent_id,created_at) VALUES(?,?,?,?,?)`, id, tenantID, name, p, store.Now()); e != nil {
				return ""
			}
		}
		parent = id
		_ = i
	}
	return parent
}
