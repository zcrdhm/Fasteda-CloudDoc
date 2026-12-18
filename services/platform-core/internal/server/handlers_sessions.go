package server

import (
	"net/http"
	"strings"

	"github.com/fasteda/drive/internal/authutil"
)

// tagSession 记录这次登录的浏览器和来源地址，供「登录设备」列表辨认。tok 是刚签发的会话令牌。
func (a *App) tagSession(tok string, r *http.Request) {
	if tok == "" || r == nil {
		return
	}
	ua := strings.TrimSpace(r.UserAgent())
	if len(ua) > 200 {
		ua = ua[:200]
	}
	ip := r.RemoteAddr
	if i := strings.LastIndex(ip, ":"); i > 0 && !strings.Contains(ip[i+1:], "]") {
		ip = strings.Trim(ip[:i], "[]")
	}
	_, _ = a.Store.DB.Exec(`UPDATE sessions SET user_agent=?, ip=? WHERE token_hash=?`, ua, ip, authutil.SHA256Hex(tok))
}

// handleListMySessions 列出当前账号尚未过期的登录会话。
func (a *App) handleListMySessions(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	cur := authutil.SHA256Hex(bearerOrCookie(r))
	rows, err := a.Store.DB.Query(`SELECT id, token_hash, COALESCE(user_agent,''), COALESCE(ip,''), created_at, expires_at
		FROM sessions WHERE user_id=? ORDER BY created_at DESC`, c.UserID)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, th, ua, ip, created, exp string
		if rows.Scan(&id, &th, &ua, &ip, &created, &exp) != nil {
			continue
		}
		if isSessionExpired(exp) {
			continue
		}
		items = append(items, map[string]any{
			"id": id, "user_agent": ua, "ip": ip, "created_at": created, "expires_at": exp, "current": th == cur,
		})
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

// handleRevokeMySession 注销指定的一个会话（可以是当前会话，等同退出）。
func (a *App) handleRevokeMySession(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	res, err := a.Store.DB.Exec(`DELETE FROM sessions WHERE id=? AND user_id=?`, id, c.UserID)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, 404, "session not found")
		return
	}
	a.audit(c.TenantID, c.UserID, "auth.session.revoke", "session", id, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleRevokeOtherSessions 注销除当前会话以外的全部登录会话（其他设备、其他浏览器）。
func (a *App) handleRevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	cur := authutil.SHA256Hex(bearerOrCookie(r))
	res, err := a.Store.DB.Exec(`DELETE FROM sessions WHERE user_id=? AND token_hash<>?`, c.UserID, cur)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	n, _ := res.RowsAffected()
	a.audit(c.TenantID, c.UserID, "auth.session.revoke_others", "user", c.UserID, "")
	writeJSON(w, 200, map[string]any{"ok": true, "revoked": n})
}
