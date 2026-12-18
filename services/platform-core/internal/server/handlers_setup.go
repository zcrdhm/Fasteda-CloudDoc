package server

import (
	"errors"
	"net/http"
	"strings"
)

func (a *App) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	ns := a.needsSetup()
	resp := map[string]any{"needs_setup": ns}
	if ns {
		resp["default_email"] = a.Cfg.AdminEmail
	}
	writeJSON(w, 200, resp)
}

func (a *App) handleSetupInit(w http.ResponseWriter, r *http.Request) {
	if !a.needsSetup() {
		writeErr(w, 409, "already initialized")
		return
	}
	var req struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		OrgName     string `json:"org_name"`
		Remember    *bool  `json:"remember"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid json")
		return
	}
	email := strings.TrimSpace(req.Email)
	if email == "" || !strings.Contains(email, "@") || strings.ContainsAny(email, " \t\r\n") {
		writeErr(w, 400, "请输入有效的管理员邮箱")
		return
	}
	if len(req.Password) < 8 {
		writeErr(w, 400, "管理员密码至少需要 8 位")
		return
	}
	uid, tid, err := a.bootstrapInitialAdmin(email, req.DisplayName, req.Password, req.OrgName)
	if err != nil {
		if errors.Is(err, errAlreadyInitialized) {
			writeErr(w, 409, "already initialized")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}
	remember := true
	if req.Remember != nil {
		remember = *req.Remember
	}
	tok, cookieTTL, err := a.issueLoginSession(uid, tid, email, remember)
	if err != nil {
		writeErr(w, 500, "internal error")
		return
	}
	a.tagSession(tok, r)
	setSessionCookie(w, r, tok, cookieTTL)
	a.audit(tid, uid, "system.setup", "tenant", tid, email)
	writeJSON(w, 200, map[string]any{
		"token": tok, "user_id": uid, "tenant_id": tid, "email": email, "remember": remember,
	})
}
