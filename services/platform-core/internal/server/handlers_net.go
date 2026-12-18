package server

import (
	"net/http"
	"strings"
)

func (a *App) handleGetServerSettings(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if c.ShareMode || !a.requireTenantAdmin(c) {
		writeErr(w, 403, "需要管理员权限")
		return
	}
	a.netMu.Lock()
	s := a.settings
	running := a.net != nil
	public := a.Cfg.PublicURL
	a.netMu.Unlock()
	writeJSON(w, 200, serverSettingsView(s, public, running))
}

func (a *App) handlePutServerSettings(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if c.ShareMode || !a.requireTenantAdmin(c) {
		writeErr(w, 403, "需要管理员权限")
		return
	}
	var req ServerSettings
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "请求格式不正确")
		return
	}
	s := req.normalized()
	if s.LetsEncrypt && s.ACMEEmail == "" {
		s.ACMEEmail = strings.TrimSpace(a.Cfg.AdminEmail)
	}
	if err := s.validate(); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	plan, err := a.prepareSwap(s)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if err := writeServerSettings(serverSettingsPath(a.Cfg.DataDir), s); err != nil {
		if plan != nil {
			plan.abort()
		}
		writeErr(w, 500, "无法保存设置")
		return
	}
	a.netMu.Lock()
	a.settings = s
	a.applySettings(s)
	running := a.net != nil
	public := a.Cfg.PublicURL
	a.netMu.Unlock()
	deferred := plan.commit()
	msg := "已保存，下次启动服务时生效"
	if running && deferred {
		msg = "已保存。正在切换当前端口，请稍候用新地址打开"
	} else if running {
		msg = "已保存并已切换监听"
	}
	a.audit(c.TenantID, c.UserID, "server.settings", "server", "", public)
	view := serverSettingsView(s, public, running)
	view["ok"] = true
	view["applied"] = running
	view["message"] = msg
	writeJSON(w, 200, view)
}

func serverSettingsView(s ServerSettings, public string, running bool) map[string]any {
	return map[string]any{
		"host":         s.Host,
		"port":         s.Port,
		"domain":       s.Domain,
		"lets_encrypt": s.LetsEncrypt,
		"acme_email":   s.ACMEEmail,
		"public_url":   public,
		"running":      running,
	}
}
