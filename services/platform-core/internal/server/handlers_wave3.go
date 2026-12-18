package server

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/fasteda/drive/internal/store"
)

func (a *App) nodePath(tenantID, nodeID string) []map[string]any {
	var path []map[string]any
	cur := nodeID
	for i := 0; i < 64 && cur != ""; i++ {
		var id, name, typ string
		var parent sql.NullString
		err := a.Store.DB.QueryRow(`SELECT id,name,type,parent_id FROM nodes WHERE id=? AND tenant_id=?`, cur, tenantID).
			Scan(&id, &name, &typ, &parent)
		if err != nil {
			break
		}
		label := name
		if !parent.Valid {
			label = "/"
		}
		path = append([]map[string]any{{"id": id, "name": label, "type": typ}}, path...)
		if !parent.Valid {
			break
		}
		cur = parent.String
	}
	return path
}

type zipFileEnt struct {
	name, hash string
	size       int64
}

func (a *App) collectFilesRecursive(folderID, prefix string, files *[]zipFileEnt, total *int64) {
	rows, err := a.Store.DB.Query(`SELECT id,name,type,size,content_hash FROM nodes WHERE parent_id=? AND status='active'`, folderID)
	if err != nil {
		return
	}
	defer rows.Close()
	type row struct {
		id, name, typ string
		size          int64
		hash          sql.NullString
	}
	var list []row
	for rows.Next() {
		var r row
		_ = rows.Scan(&r.id, &r.name, &r.typ, &r.size, &r.hash)
		list = append(list, r)
	}
	for _, r := range list {
		p := r.name
		if prefix != "" {
			p = prefix + "/" + r.name
		}
		if r.typ == "folder" {
			a.collectFilesRecursive(r.id, p, files, total)
			continue
		}
		if r.hash.String == "" {
			continue
		}
		*total += r.size
		*files = append(*files, zipFileEnt{name: p, hash: r.hash.String, size: r.size})
	}
}

func (a *App) handleGlobalSearch(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, 200, map[string]any{"items": []any{}})
		return
	}
	rows, err := a.Store.DB.Query(`
		SELECT n.id,n.name,n.type,n.size,n.content_hash,n.updated_at,n.workspace_id,n.parent_id,w.name,w.kind
		FROM nodes n
		JOIN workspaces w ON w.id=n.workspace_id
		JOIN workspace_members wm ON wm.workspace_id=w.id AND wm.user_id=?
		WHERE n.tenant_id=? AND n.status='active' AND n.name LIKE ?
		ORDER BY n.updated_at DESC LIMIT 100`, c.UserID, c.TenantID, "%"+q+"%")
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, name, typ, wsID string
		var size int64
		var hash, updated, parent, wsName, wsKind sql.NullString
		_ = rows.Scan(&id, &name, &typ, &size, &hash, &updated, &wsID, &parent, &wsName, &wsKind)
		perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
		if err != nil || !perm.Allows(PermView) {
			continue
		}
		m := a.nodeItemMap(id, name, typ, size, hash.String, updated.String, a.isFavorited(c.UserID, id))
		m["workspace_id"] = wsID
		m["workspace_name"] = wsName.String
		m["workspace_kind"] = wsKind.String
		m["parent_id"] = parent.String
		m["path"] = a.nodePath(c.TenantID, id)
		items = append(items, m)
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items, "q": q})
}

func (a *App) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wsID := r.URL.Query().Get("workspace_id")
	if wsID == "" {
		writeErr(w, 400, "workspace_id required")
		return
	}
	var role string
	err := a.Store.DB.QueryRow(`SELECT role FROM workspace_members WHERE workspace_id=? AND user_id=?`, wsID, c.UserID).Scan(&role)
	if err != nil || !workspaceRolePerm(role).Allows(PermManage) {
		if !a.requireTenantAdmin(c) {
			writeErr(w, 403, "forbidden")
			return
		}
	}
	rows, err := a.Store.DB.Query(`SELECT n.id FROM nodes n JOIN trash_meta t ON t.node_id=n.id
		WHERE n.tenant_id=? AND n.workspace_id=? AND n.status='trashed'`, c.TenantID, wsID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	var purged []string
	var failed []map[string]string
	for _, id := range ids {
		if err := a.purgeNode(c.TenantID, c.UserID, id); err != nil {
			failed = append(failed, map[string]string{"id": id, "error": err.Error()})
			continue
		}
		purged = append(purged, id)
	}
	a.audit(c.TenantID, c.UserID, "trash.empty", "workspace", wsID, store.Now())
	writeJSON(w, 200, map[string]any{"purged": purged, "failed": failed})
}

func (a *App) handleNavCounts(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	var recents, favorites, shared, trash int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM node_access a JOIN nodes n ON n.id=a.node_id
		WHERE a.user_id=? AND n.tenant_id=? AND n.status='active'`, c.UserID, c.TenantID).Scan(&recents)
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM favorites f JOIN nodes n ON n.id=f.node_id
		WHERE f.user_id=? AND n.tenant_id=? AND n.status='active'`, c.UserID, c.TenantID).Scan(&favorites)
	_ = a.Store.DB.QueryRow(`
		SELECT COUNT(DISTINCT n.id) FROM acl_entries ae JOIN nodes n ON n.id=ae.node_id
		WHERE ae.tenant_id=? AND ae.principal_type='user' AND ae.principal_id=? AND n.status='active'
		  AND n.parent_id IS NOT NULL
		  AND NOT EXISTS (
		    SELECT 1 FROM workspaces w JOIN workspace_members wm ON wm.workspace_id=w.id
		    WHERE w.id=n.workspace_id AND w.kind='personal' AND wm.user_id=? AND wm.role='owner'
		  )`, c.TenantID, c.UserID, c.UserID).Scan(&shared)
	if currentWs := r.URL.Query().Get("workspace_id"); currentWs != "" {
		_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM nodes n JOIN trash_meta t ON t.node_id=n.id
			WHERE n.tenant_id=? AND n.workspace_id=? AND n.status='trashed'`, c.TenantID, currentWs).Scan(&trash)
	}
	writeJSON(w, 200, map[string]any{
		"recents": recents, "favorites": favorites, "shared": shared, "trash": trash,
	})
}

func (a *App) handleNodeActivity(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, nil)
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	rows, err := a.Store.DB.Query(`
		SELECT actor_id,action,detail,created_at FROM audit_events
		WHERE tenant_id=? AND resource_id=? ORDER BY created_at DESC LIMIT 20`, c.TenantID, id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var action, created string
		var actor, detail sql.NullString
		_ = rows.Scan(&actor, &action, &detail, &created)
		items = append(items, map[string]any{
			"actor_id": actor.String, "action": action, "detail": detail.String, "created_at": created,
		})
	}
	if items == nil {
		items = []map[string]any{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}