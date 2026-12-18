package server

import (
	"database/sql"
	"net/http"
	"sort"
	"strings"

	"github.com/fasteda/drive/internal/store"
)

// handleAdminListWorkspaces 管理端「空间」总览：租户内所有空间（不要求管理员是成员），
// 一行里同时给出存储位置、成员数、配额使用与水印规则概况，替代原先分散的空间/配额两张表。
func (a *App) handleAdminListWorkspaces(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	where := `w.tenant_id=?`
	args := []any{c.TenantID}
	if kind == "shared" {
		where += ` AND w.kind<>'personal'`
	} else if kind != "" {
		where += ` AND w.kind=?`
		args = append(args, kind)
	}
	if q != "" {
		where += ` AND (w.name LIKE ? OR COALESCE(u.email,'') LIKE ? OR COALESCE(u.display_name,'') LIKE ?)`
		like := "%" + q + "%"
		args = append(args, like, like, like)
	}
	rows, err := a.Store.DB.Query(`
		SELECT w.id,w.name,w.kind,w.created_at,COALESCE(w.enabled,1),COALESCE(w.allow_share_links,1),
		       COALESCE(w.default_member_role,'editor'),COALESCE(w.storage_id,'default'),
		       COALESCE((SELECT s.name FROM storage_locations s WHERE s.id=w.storage_id),''),
		       COALESCE(u.email,''),COALESCE(u.display_name,''),
		       COALESCE(q.limit_bytes,0),COALESCE(q.used_bytes,0),COALESCE(q.reserved_bytes,0),
		       (SELECT COUNT(1) FROM workspace_members m WHERE m.workspace_id=w.id),
		       COALESCE((SELECT mode FROM watermark_rules x WHERE x.workspace_id=w.id AND x.node_id=''),''),
		       (SELECT COUNT(1) FROM watermark_rules x WHERE x.workspace_id=w.id AND x.node_id<>'')
		FROM workspaces w
		LEFT JOIN users u ON u.id=w.owner_id
		LEFT JOIN quotas q ON q.workspace_id=w.id
		WHERE `+where+`
		ORDER BY CASE w.kind WHEN 'company' THEN 0 WHEN 'team' THEN 1 ELSE 2 END, w.name`, args...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	var totalUsed, totalLimit int64
	counts := map[string]int{}
	for rows.Next() {
		var id, name, kd, created, defRole, storageID, storageName, ownerEmail, ownerName, wmMode string
		var enabled, allowShare, members, folderRules int
		var limit, used, reserved int64
		if err := rows.Scan(&id, &name, &kd, &created, &enabled, &allowShare, &defRole, &storageID, &storageName,
			&ownerEmail, &ownerName, &limit, &used, &reserved, &members, &wmMode, &folderRules); err != nil {
			continue
		}
		counts[kd]++
		totalUsed += used
		totalLimit += limit
		items = append(items, map[string]any{
			"id": id, "name": name, "kind": kd, "created_at": created,
			"enabled": enabled == 1, "allow_share_links": allowShare == 1, "default_member_role": defRole,
			"storage_id": storageID, "storage_name": storageName,
			"owner_email": ownerEmail, "owner_name": ownerName, "member_count": members,
			"quota":     map[string]any{"limit_bytes": limit, "used_bytes": used, "reserved_bytes": reserved},
			"watermark": map[string]any{"mode": wmMode, "folder_rules": folderRules},
		})
	}
	writeJSON(w, 200, map[string]any{
		"items": items,
		"stats": map[string]any{"total": len(items), "by_kind": counts, "used_bytes": totalUsed, "limit_bytes": totalLimit},
	})
}

func wmRuleJSON(r *wmRule) map[string]any {
	if r == nil {
		return nil
	}
	return map[string]any{"mode": r.Mode, "text": r.Text, "opacity": r.Opacity,
		"angle": r.Angle, "gap_x": r.GapX, "gap_y": r.GapY, "font_size": r.FontSize,
		"on_preview": r.OnPreview, "on_share": r.OnShare, "on_download": r.OnDownload}
}

// folderPaths 返回空间内全部有效目录 id→完整路径（根目录路径为 "/"）。
func (a *App) folderPaths(wsID string) (map[string]string, error) {
	rows, err := a.Store.DB.Query(`SELECT id,name,COALESCE(parent_id,'') FROM nodes WHERE workspace_id=? AND type='folder' AND status='active' LIMIT 20000`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type fn struct{ name, parent string }
	all := map[string]fn{}
	for rows.Next() {
		var id, name, parent string
		_ = rows.Scan(&id, &name, &parent)
		all[id] = fn{name, parent}
	}
	out := make(map[string]string, len(all))
	var build func(id string, depth int) string
	build = func(id string, depth int) string {
		if p, ok := out[id]; ok {
			return p
		}
		n, ok := all[id]
		if !ok || depth > 64 {
			return ""
		}
		var p string
		if n.parent == "" {
			p = "/"
		} else {
			pp := build(n.parent, depth+1)
			if pp == "/" || pp == "" {
				p = "/" + n.name
			} else {
				p = pp + "/" + n.name
			}
		}
		out[id] = p
		return p
	}
	for id := range all {
		build(id, 0)
	}
	return out, nil
}

// handleAdminGetWatermark 返回某空间的水印规则：空间级规则 + 各目录规则 + 可选目录列表 + 租户默认。
func (a *App) handleAdminGetWatermark(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	wsID := chiURLParam(r, "wsID")
	var n int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspaces WHERE id=? AND tenant_id=?`, wsID, c.TenantID).Scan(&n); err != nil || n == 0 {
		writeErr(w, 404, "not found")
		return
	}
	paths, err := a.folderPaths(wsID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	wsRule, _ := a.loadWMRule(wsID, "")
	rows, err := a.Store.DB.Query(`SELECT node_id FROM watermark_rules WHERE workspace_id=? AND node_id<>''`, wsID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	var ruleNodes []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ruleNodes = append(ruleNodes, id)
	}
	rows.Close()
	rules := []map[string]any{}
	for _, id := range ruleNodes {
		rl, _ := a.loadWMRule(wsID, id)
		p, ok := paths[id]
		if !ok {
			p = "（目录已删除）"
		}
		m := wmRuleJSON(rl)
		m["node_id"] = id
		m["path"] = p
		rules = append(rules, m)
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i]["path"].(string) < rules[j]["path"].(string) })
	folders := make([]map[string]any, 0, len(paths))
	for id, p := range paths {
		if p == "/" {
			continue // 根目录等同于「整个空间」规则
		}
		folders = append(folders, map[string]any{"id": id, "path": p})
	}
	sort.Slice(folders, func(i, j int) bool { return folders[i]["path"].(string) < folders[j]["path"].(string) })
	wm, _, text, opacity, onPrev, onShare, onDL := a.loadTenantPolicy(c.TenantID)
	st := a.loadTenantWMStyle(c.TenantID)
	writeJSON(w, 200, map[string]any{
		"workspace_rule": wmRuleJSON(wsRule),
		"folder_rules":   rules,
		"folders":        folders,
		"tenant_default": map[string]any{"enabled": wm == 1, "text": text, "opacity": opacity,
			"angle": st.Angle, "gap_x": st.GapX, "gap_y": st.GapY, "font_size": st.FontSize,
			"on_preview": onPrev == 1, "on_share": onShare == 1, "on_download": onDL == 1},
	})
}

// handleAdminPutWatermark 设置/清除空间或目录的水印规则。
// body: {node_id?, mode: inherit|on|off, text?, opacity?, on_preview?, on_share?, on_download?}
// node_id 为空表示空间级规则；mode=inherit 表示删除规则（沿用上一级）。
func (a *App) handleAdminPutWatermark(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	wsID := chiURLParam(r, "wsID")
	var req struct {
		NodeID     string   `json:"node_id"`
		Mode       string   `json:"mode"`
		Text       *string  `json:"text"`
		Opacity    *float64 `json:"opacity"`
		Angle      *float64 `json:"angle"`
		GapX       *int     `json:"gap_x"`
		GapY       *int     `json:"gap_y"`
		FontSize   *int     `json:"font_size"`
		OnPreview  *bool    `json:"on_preview"`
		OnShare    *bool    `json:"on_share"`
		OnDownload *bool    `json:"on_download"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	var n int
	if err := a.Store.DB.QueryRow(`SELECT COUNT(1) FROM workspaces WHERE id=? AND tenant_id=?`, wsID, c.TenantID).Scan(&n); err != nil || n == 0 {
		writeErr(w, 404, "not found")
		return
	}
	if req.NodeID != "" {
		var typ, st string
		var parent sql.NullString
		if err := a.Store.DB.QueryRow(`SELECT type,status,parent_id FROM nodes WHERE id=? AND workspace_id=? AND tenant_id=?`, req.NodeID, wsID, c.TenantID).Scan(&typ, &st, &parent); err != nil || typ != "folder" || st != "active" {
			writeErr(w, 400, "node must be an active folder in this workspace")
			return
		}
		if !parent.Valid {
			writeErr(w, 400, "root folder: use the workspace-level rule")
			return
		}
	}
	switch req.Mode {
	case "inherit":
		_, _ = a.Store.DB.Exec(`DELETE FROM watermark_rules WHERE workspace_id=? AND node_id=?`, wsID, req.NodeID)
		a.audit(c.TenantID, c.UserID, "watermark.rule", "workspace", wsID, "inherit "+req.NodeID)
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	case "on", "off":
	default:
		writeErr(w, 400, "mode must be inherit, on or off")
		return
	}
	var text any
	if req.Text != nil && strings.TrimSpace(*req.Text) != "" {
		text = strings.TrimSpace(*req.Text)
	}
	var opacity any
	if req.Opacity != nil {
		if *req.Opacity < 0.05 || *req.Opacity > 1 {
			writeErr(w, 400, "opacity must be between 0.05 and 1")
			return
		}
		opacity = *req.Opacity
	}
	var angle, gapX, gapY, fontSize any
	if req.Angle != nil {
		if *req.Angle < -180 || *req.Angle > 180 {
			writeErr(w, 400, "angle must be between -180 and 180")
			return
		}
		angle = normAngle(*req.Angle)
	}
	for _, g := range []struct {
		v    *int
		name string
		dst  *any
	}{{req.GapX, "gap_x", &gapX}, {req.GapY, "gap_y", &gapY}} {
		if g.v != nil {
			if *g.v < 0 || *g.v > wmMaxGap {
				writeErr(w, 400, g.name+" must be between 0 and 600")
				return
			}
			*g.dst = *g.v
		}
	}
	if req.FontSize != nil {
		if *req.FontSize < wmMinFont || *req.FontSize > wmMaxFont {
			writeErr(w, 400, "font_size must be between 8 and 96")
			return
		}
		fontSize = *req.FontSize
	}
	bi := func(b *bool) any {
		if b == nil {
			return nil
		}
		if *b {
			return 1
		}
		return 0
	}
	if req.Mode == "off" {
		text, opacity = nil, nil
		angle, gapX, gapY, fontSize = nil, nil, nil, nil
		req.OnPreview, req.OnShare, req.OnDownload = nil, nil, nil
	}
	_, err := a.Store.DB.Exec(`INSERT INTO watermark_rules(tenant_id,workspace_id,node_id,mode,text,opacity,angle,gap_x,gap_y,font_size,on_preview,on_share,on_download,updated_by,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(workspace_id,node_id) DO UPDATE SET mode=excluded.mode,text=excluded.text,opacity=excluded.opacity,
		  angle=excluded.angle,gap_x=excluded.gap_x,gap_y=excluded.gap_y,font_size=excluded.font_size,
		  on_preview=excluded.on_preview,on_share=excluded.on_share,on_download=excluded.on_download,
		  updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
		c.TenantID, wsID, req.NodeID, req.Mode, text, opacity, angle, gapX, gapY, fontSize, bi(req.OnPreview), bi(req.OnShare), bi(req.OnDownload), c.UserID, store.Now())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	a.audit(c.TenantID, c.UserID, "watermark.rule", "workspace", wsID, req.Mode+" "+req.NodeID)
	writeJSON(w, 200, map[string]any{"ok": true})
}
