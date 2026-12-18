package server

import (
	"fmt"
	"net/http"
	"strings"
)

// Management of accounts that came from AD / FreeIPA (sync, CSV import, JIT login or manual binding).

type dirAccount struct {
	UserID       string `json:"user_id"`
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	Role         string `json:"role"`
	Disabled     bool   `json:"disabled"`
	AutoDisabled bool   `json:"auto_disabled"`
	ConnectorID  string `json:"connector_id"`
	ConnectorTyp string `json:"connector_type"`
	ConnectorHst string `json:"connector_host"`
	DirUsername  string `json:"directory_username"`
	Source       string `json:"source"` // sync | import | jit | bind
	Status       string `json:"status"` // active | missing  (directory presence)
	Departments  string `json:"departments"`
	LastSeenAt   string `json:"last_seen_at"`
	LastLoginAt  string `json:"last_login_at"`
	BoundAt      string `json:"bound_at"`
	UsedBytes    int64  `json:"used_bytes"`
	LimitBytes   int64  `json:"limit_bytes"`
}

func (a *App) handleListDirectoryAccounts(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	connector := r.URL.Query().Get("connector_id")
	status := r.URL.Query().Get("status") // active | disabled | missing
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	query := `SELECT u.id,u.email,u.display_name,COALESCE(u.role,'user'),COALESCE(u.disabled,0),COALESCE(b.auto_disabled,0),
		b.connector_id,COALESCE(c.type,''),COALESCE(c.host,''),b.directory_username,COALESCE(b.source,'sync'),COALESCE(b.status,'active'),
		COALESCE((SELECT group_concat(o.name,'、') FROM user_org_units uo JOIN org_units o ON o.id=uo.org_unit_id WHERE uo.user_id=u.id),''),
		COALESCE(b.last_seen_at,''),COALESCE((SELECT MAX(s.created_at) FROM sessions s WHERE s.user_id=u.id),''),b.bound_at,
		COALESCE((SELECT qt.used_bytes FROM quotas qt JOIN workspaces w ON w.id=qt.workspace_id WHERE w.owner_id=u.id AND w.kind='personal' LIMIT 1),0),
		COALESCE((SELECT qt.limit_bytes FROM quotas qt JOIN workspaces w ON w.id=qt.workspace_id WHERE w.owner_id=u.id AND w.kind='personal' LIMIT 1),0)
		FROM directory_bindings b JOIN users u ON u.id=b.user_id LEFT JOIN directory_connectors c ON c.id=b.connector_id
		WHERE b.tenant_id=?`
	args := []any{c.TenantID}
	if connector != "" {
		query += ` AND b.connector_id=?`
		args = append(args, connector)
	}
	query += ` ORDER BY u.email`
	rows, err := a.Store.DB.Query(query, args...)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	defer rows.Close()

	items := []dirAccount{}
	stats := map[string]int{"total": 0, "active": 0, "disabled": 0, "missing": 0}
	for rows.Next() {
		var x dirAccount
		var dis, autoDis int
		if err := rows.Scan(&x.UserID, &x.Email, &x.DisplayName, &x.Role, &dis, &autoDis, &x.ConnectorID, &x.ConnectorTyp, &x.ConnectorHst,
			&x.DirUsername, &x.Source, &x.Status, &x.Departments, &x.LastSeenAt, &x.LastLoginAt, &x.BoundAt, &x.UsedBytes, &x.LimitBytes); err != nil {
			continue
		}
		x.Disabled, x.AutoDisabled = dis == 1, autoDis == 1
		if q != "" && !strings.Contains(strings.ToLower(x.Email+" "+x.DisplayName+" "+x.DirUsername+" "+x.Departments), q) {
			continue
		}
		stats["total"]++
		if x.Disabled {
			stats["disabled"]++
		}
		if x.Status == "missing" {
			stats["missing"]++
		}
		if !x.Disabled && x.Status != "missing" {
			stats["active"]++
		}
		switch status {
		case "disabled":
			if !x.Disabled {
				continue
			}
		case "missing":
			if x.Status != "missing" {
				continue
			}
		case "active":
			if x.Disabled || x.Status == "missing" {
				continue
			}
		}
		items = append(items, x)
	}
	page, pageSize, paged := parsePagination(r)
	out, total, totalPages, outPageSize := paginateSlice(items, page, pageSize, paged)
	writeJSON(w, 200, map[string]any{
		"items": out, "stats": stats,
		"total": total, "page": page, "page_size": outPageSize, "total_pages": totalPages,
	})
}

type dirAccountBatchReq struct {
	UserIDs     []string `json:"user_ids"`
	Action      string   `json:"action"` // enable | disable | unbind | set_quota
	ConnectorID string   `json:"connector_id"`
	LimitGB     float64  `json:"limit_gb"`
}

func (a *App) handleDirectoryAccountsBatch(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	var req dirAccountBatchReq
	if err := readJSON(r, &req); err != nil || len(req.UserIDs) == 0 {
		writeErr(w, 400, "user_ids required")
		return
	}
	if len(req.UserIDs) > 1000 {
		writeErr(w, 400, "too many users")
		return
	}
	switch req.Action {
	case "enable", "disable", "unbind":
	case "set_quota":
		if req.LimitGB <= 0 || req.LimitGB > 1024*1024 {
			writeErr(w, 400, "limit_gb must be between 0 and 1048576")
			return
		}
	default:
		writeErr(w, 400, "unknown action")
		return
	}
	type skip struct {
		UserID string `json:"user_id"`
		Reason string `json:"reason"`
	}
	updated := 0
	skipped := []skip{}
	for _, uid := range req.UserIDs {
		// only directory accounts of this tenant are manageable through this endpoint
		var n int
		bq := `SELECT COUNT(1) FROM directory_bindings WHERE tenant_id=? AND user_id=?`
		bargs := []any{c.TenantID, uid}
		if req.ConnectorID != "" {
			bq += ` AND connector_id=?`
			bargs = append(bargs, req.ConnectorID)
		}
		if err := a.Store.DB.QueryRow(bq, bargs...).Scan(&n); err != nil || n == 0 {
			skipped = append(skipped, skip{uid, "not a directory account"})
			continue
		}
		switch req.Action {
		case "disable":
			if uid == c.UserID {
				skipped = append(skipped, skip{uid, "cannot disable yourself"})
				continue
			}
			_, _ = a.Store.DB.Exec(`UPDATE users SET disabled=1 WHERE id=? AND tenant_id=?`, uid, c.TenantID)
			_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET auto_disabled=0 WHERE user_id=?`, uid) // manual decision: do not auto re-enable
			_, _ = a.Store.DB.Exec(`DELETE FROM sessions WHERE user_id=?`, uid)
			a.syncEveryoneGrants(c.TenantID)
		case "enable":
			_, _ = a.Store.DB.Exec(`UPDATE users SET disabled=0 WHERE id=? AND tenant_id=?`, uid, c.TenantID)
			_, _ = a.Store.DB.Exec(`UPDATE directory_bindings SET auto_disabled=0 WHERE user_id=?`, uid)
			a.syncEveryoneGrants(c.TenantID)
		case "unbind":
			if uid == c.UserID {
				skipped = append(skipped, skip{uid, "cannot unbind yourself"})
				continue
			}
			dq := `DELETE FROM directory_bindings WHERE tenant_id=? AND user_id=?`
			dargs := []any{c.TenantID, uid}
			if req.ConnectorID != "" {
				dq += ` AND connector_id=?`
				dargs = append(dargs, req.ConnectorID)
			}
			_, _ = a.Store.DB.Exec(dq, dargs...)
		case "set_quota":
			limit := int64(req.LimitGB * (1 << 30))
			res, err := a.Store.DB.Exec(`UPDATE quotas SET limit_bytes=? WHERE workspace_id IN (SELECT id FROM workspaces WHERE owner_id=? AND kind='personal' AND tenant_id=?)`, limit, uid, c.TenantID)
			if err != nil {
				skipped = append(skipped, skip{uid, err.Error()})
				continue
			}
			if rn, _ := res.RowsAffected(); rn == 0 {
				skipped = append(skipped, skip{uid, "no personal space"})
				continue
			}
		}
		updated++
	}
	detail := fmt.Sprintf("%d accounts", updated)
	if req.Action == "set_quota" {
		detail += fmt.Sprintf(", limit %.2f GB", req.LimitGB)
	}
	a.audit(c.TenantID, c.UserID, "admin.directory_account."+req.Action, "tenant", c.TenantID, detail)
	writeJSON(w, 200, map[string]any{"updated": updated, "skipped": skipped})
}
