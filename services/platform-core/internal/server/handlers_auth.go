package server

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
)

func (a *App) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !a.Cfg.AllowOpenRegister {
		writeErr(w, 403, "registration disabled")
		return
	}
	var req struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if err := readJSON(r, &req); err != nil || req.Email == "" || req.Password == "" {
		writeErr(w, 400, "invalid body")
		return
	}
	if req.DisplayName == "" {
		req.DisplayName = req.Email
	}
	hash, err := authutil.HashPassword(req.Password)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	tenantID := uuid.NewString()
	userID := uuid.NewString()
	wsID := uuid.NewString()
	rootID := uuid.NewString()
	now := store.Now()
	tx, err := a.Store.DB.Begin()
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	defer tx.Rollback()
	var existing int
	if err := tx.QueryRow(`SELECT COUNT(1) FROM users WHERE lower(email)=lower(?)`, req.Email).Scan(&existing); err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	if existing > 0 {
		writeErr(w, 409, "email exists")
		return
	}
	if _, err := tx.Exec(`INSERT INTO tenants(id,name,created_at) VALUES(?,?,?)`, tenantID, req.DisplayName+" Org", now); err != nil {
		writeErr(w, 400, "email may exist or db error")
		return
	}
	if _, err := tx.Exec(`INSERT INTO users(id,tenant_id,email,display_name,password_hash,created_at,role) VALUES(?,?,?,?,?,?,?)`,
		userID, tenantID, req.Email, req.DisplayName, hash, now, "admin"); err != nil {
		writeErr(w, 409, "email exists")
		return
	}
	_, _ = tx.Exec(`INSERT INTO workspaces(id,tenant_id,name,kind,owner_id,created_at) VALUES(?,?,?,?,?,?)`, wsID, tenantID, "我的文件", "personal", userID, now)
	_, _ = tx.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,?)`, wsID, userID, "owner")
	_, _ = tx.Exec(`INSERT INTO nodes(id,tenant_id,workspace_id,parent_id,name,type,status,size,inherit_acl,created_by,updated_by,created_at,updated_at)
		VALUES(?,?,?,NULL,?,?,?,?,?,?,?,?,?)`, rootID, tenantID, wsID, "/", "folder", "active", 0, 1, userID, userID, now, now)
	_, _ = tx.Exec(`INSERT INTO acl_entries(id,tenant_id,node_id,principal_type,principal_id,permission,created_at) VALUES(?,?,?,?,?,?,?)`,
		uuid.NewString(), tenantID, rootID, "user", userID, "owner", now)
	_, _ = tx.Exec(`INSERT INTO quotas(tenant_id,workspace_id,limit_bytes,used_bytes,reserved_bytes) VALUES(?,?,?,?,?)`,
		tenantID, wsID, a.Cfg.QuotaDefaultBytes, 0, 0)
	_, _ = tx.Exec(`INSERT INTO tenant_settings(tenant_id,watermark_enabled,share_links_enabled) VALUES(?,?,?)`, tenantID, 1, 1)
	if err := tx.Commit(); err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	tok, err := a.issueUserSession(userID, tenantID, req.Email, 24*time.Hour)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	a.tagSession(tok, r)
	setSessionCookie(w, r, tok, 24*time.Hour)
	a.audit(tenantID, userID, "auth.register", "user", userID, req.Email)
	writeJSON(w, 201, map[string]any{"token": tok, "user_id": userID, "tenant_id": tenantID, "workspace_id": wsID})
}

func (a *App) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		TenantID string `json:"tenant_id"`
		Remember bool   `json:"remember"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid body")
		return
	}
	ipKey := "ip:" + clientIP(r)
	acctKey := "acct:" + req.Email
	if !a.loginLimiter.allow(ipKey) || !a.loginLimiter.allow(acctKey) {
		writeErr(w, 429, "too many login attempts")
		return
	}
	type cand struct {
		id, tenantID, tenantName, hash string
		disabled                       int
	}
	var cands []cand
	var rows *sql.Rows
	var err error
	if req.TenantID != "" {
		rows, err = a.Store.DB.Query(`SELECT u.id,u.tenant_id,COALESCE(t.name,u.tenant_id),u.password_hash,COALESCE(u.disabled,0) FROM users u LEFT JOIN tenants t ON t.id=u.tenant_id WHERE u.email=? AND u.tenant_id=?`, req.Email, req.TenantID)
	} else {
		rows, err = a.Store.DB.Query(`SELECT u.id,u.tenant_id,COALESCE(t.name,u.tenant_id),u.password_hash,COALESCE(u.disabled,0) FROM users u LEFT JOIN tenants t ON t.id=u.tenant_id WHERE u.email=?`, req.Email)
	}
	if err == nil {
		for rows.Next() {
			var x cand
			_ = rows.Scan(&x.id, &x.tenantID, &x.tenantName, &x.hash, &x.disabled)
			cands = append(cands, x)
		}
		rows.Close()
	}
	var matched []cand
	for _, x := range cands {
		if authutil.CheckPassword(x.hash, req.Password) {
			matched = append(matched, x)
		}
	}
	if len(matched) == 0 {
		a.loginLimiter.recordFailure(ipKey)
		a.loginLimiter.recordFailure(acctKey)
		writeErr(w, 401, "invalid credentials")
		return
	}
	if len(matched) > 1 && req.TenantID == "" {
		tenants := make([]map[string]string, 0, len(matched))
		for _, m := range matched {
			tenants = append(tenants, map[string]string{"id": m.tenantID, "name": m.tenantName})
		}
		writeJSON(w, 409, map[string]any{
			"error":   "请选择要登录的组织",
			"code":    "tenant_required",
			"tenants": tenants,
		})
		return
	}
	chosen := matched[0]
	if chosen.disabled == 1 {
		writeErr(w, 403, "account disabled")
		return
	}
	a.loginLimiter.reset(ipKey)
	a.loginLimiter.reset(acctKey)
	id, tenantID := chosen.id, chosen.tenantID
	tok, cookieTTL, err := a.issueLoginSession(id, tenantID, req.Email, req.Remember)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	a.tagSession(tok, r)
	setSessionCookie(w, r, tok, cookieTTL)
	a.audit(tenantID, id, "auth.login", "user", id, "password")
	writeJSON(w, 200, map[string]any{"token": tok, "user_id": id, "tenant_id": tenantID, "remember": req.Remember})
}

func (a *App) handleMe(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	a.ensureUserPersonalWorkspace(c.TenantID, c.UserID)
	a.enrollUserIntoCompanySpaces(c.TenantID, c.UserID)
	a.enrollUserIntoEveryoneSpaces(c.TenantID, c.UserID)
	var email, name string
	_ = a.Store.DB.QueryRow(`SELECT email,display_name FROM users WHERE id=?`, c.UserID).Scan(&email, &name)
	wss, err := a.listWorkspaceItems(c.TenantID, c.UserID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	isAdmin := a.requireTenantAdmin(c)
	wm := a.watermarkForUser(c.TenantID, c.UserID)
	var dirBound int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM directory_bindings WHERE user_id=? AND tenant_id=?`, c.UserID, c.TenantID).Scan(&dirBound)
	writeJSON(w, 200, map[string]any{
		"id": c.UserID, "tenant_id": c.TenantID, "email": email, "display_name": name,
		"is_admin": isAdmin, "directory_user": dirBound > 0, "workspaces": wss, "watermark": wm,
	})
}

const (
	sessionDefault  = 24 * time.Hour
	sessionRemember = 30 * 24 * time.Hour
)

// issueLoginSession 签发登录会话。勾选保持登录时令牌和 Cookie 都是 30 天；
// 否则令牌 24 小时，Cookie 在关闭浏览器后失效。
func (a *App) issueLoginSession(userID, tenantID, email string, remember bool) (token string, cookieTTL time.Duration, err error) {
	ttl := sessionDefault
	if remember {
		ttl = sessionRemember
		cookieTTL = sessionRemember
	}
	token, err = a.issueUserSession(userID, tenantID, email, ttl)
	return token, cookieTTL, err
}

func (a *App) issueUserSession(userID, tenantID, email string, ttl time.Duration) (string, error) {
	tok, err := authutil.IssueJWT(a.Cfg.JWTSecret, userID, tenantID, email, ttl)
	if err != nil {
		return "", err
	}
	now := store.Now()
	exp := time.Now().UTC().Add(ttl).Format(time.RFC3339Nano)
	_, err = a.Store.DB.Exec(`INSERT INTO sessions(id,user_id,token_hash,expires_at,created_at) VALUES(?,?,?,?,?)`,
		uuid.NewString(), userID, authutil.SHA256Hex(tok), exp, now)
	if err != nil {
		return "", err
	}
	return tok, nil
}

func (a *App) handleLogout(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	tok := bearerOrCookie(r)
	if tok != "" {
		_, _ = a.Store.DB.Exec(`DELETE FROM sessions WHERE token_hash=? AND user_id=?`, authutil.SHA256Hex(tok), c.UserID)
	}
	clearSessionCookie(w, r)
	a.audit(c.TenantID, c.UserID, "auth.logout", "user", c.UserID, "")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) findUserByEmail(email string) (id, tenantID, hash string, err error) {
	err = a.Store.DB.QueryRow(`SELECT id,tenant_id,password_hash FROM users WHERE email=?`, email).Scan(&id, &tenantID, &hash)
	if err == sql.ErrNoRows {
		return "", "", "", err
	}
	return
}
