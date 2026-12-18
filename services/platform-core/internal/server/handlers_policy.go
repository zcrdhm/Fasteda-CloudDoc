package server

import (
	"database/sql"
	"net/http"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/store"
)

type watermarkPolicy struct {
	Enabled    bool    `json:"enabled"`
	Text       string  `json:"text"`
	Opacity    float64 `json:"opacity"`
	Angle      float64 `json:"angle"`     // 倾斜角度（度，顺时针为正）
	GapX       int     `json:"gap_x"`     // 横向间距 px
	GapY       int     `json:"gap_y"`     // 纵向间距 px
	FontSize   int     `json:"font_size"` // 字号 px
	OnPreview  bool    `json:"on_preview"`
	OnShare    bool    `json:"on_share"`
	OnDownload bool    `json:"on_download"`
	Rendered   string  `json:"rendered,omitempty"`
}

func (a *App) loadTenantPolicy(tenantID string) (wmEnabled, shareEnabled int, text string, opacity float64, onPreview, onShare, onDownload int) {
	wmEnabled, shareEnabled = 0, 1
	text = "{display_name} {email}"
	opacity = 0.12
	onPreview, onShare, onDownload = 1, 1, 0
	_ = a.Store.DB.QueryRow(`SELECT watermark_enabled, share_links_enabled,
		COALESCE(watermark_text,''), COALESCE(watermark_opacity,0.12),
		COALESCE(watermark_on_preview,1), COALESCE(watermark_on_share,1), COALESCE(watermark_on_download,0)
		FROM tenant_settings WHERE tenant_id=?`, tenantID).
		Scan(&wmEnabled, &shareEnabled, &text, &opacity, &onPreview, &onShare, &onDownload)
	if text == "" {
		text = "{display_name} {email}"
	}
	if opacity <= 0 || opacity > 1 {
		opacity = 0.12
	}
	return
}

func (a *App) renderWatermarkText(tmpl, displayName, email string) string {
	out := tmpl
	out = strings.ReplaceAll(out, "{display_name}", displayName)
	out = strings.ReplaceAll(out, "{user}", displayName)
	out = strings.ReplaceAll(out, "{email}", email)
	out = strings.ReplaceAll(out, "{time}", time.Now().Format("2006-01-02 15:04"))
	return strings.TrimSpace(out)
}

func (a *App) watermarkForUser(tenantID, userID string) watermarkPolicy {
	wm, _, text, opacity, onPrev, onShare, onDL := a.loadTenantPolicy(tenantID)
	var email, name string
	_ = a.Store.DB.QueryRow(`SELECT email,display_name FROM users WHERE id=?`, userID).Scan(&email, &name)
	if name == "" && strings.HasPrefix(userID, "share:") {
		name = "外链访客"
		if email == "" {
			email = "share@link"
		}
	}
	p := watermarkPolicy{
		Enabled:    wm == 1,
		Text:       text,
		Opacity:    opacity,
		OnPreview:  onPrev == 1,
		OnShare:    onShare == 1,
		OnDownload: onDL == 1,
		Rendered:   a.renderWatermarkText(text, name, email),
	}
	return p.withStyle(a.loadTenantWMStyle(tenantID))
}

// wmRule 是某个空间/目录上的水印规则。mode: on 强制开启，off 强制关闭；
// 为 nil 的字段表示沿用上一级（目录 → 空间 → 租户默认）。
type wmRule struct {
	Mode       string
	Text       *string
	Opacity    *float64
	Angle      *float64
	GapX       *int
	GapY       *int
	FontSize   *int
	OnPreview  *bool
	OnShare    *bool
	OnDownload *bool
}

func (a *App) loadWMRule(wsID, nodeID string) (*wmRule, bool) {
	var r wmRule
	var text sql.NullString
	var op sql.NullFloat64
	var pv, sh, dl sql.NullInt64
	var ang sql.NullFloat64
	var gx, gy, fs sql.NullInt64
	err := a.Store.DB.QueryRow(`SELECT mode,text,opacity,on_preview,on_share,on_download,angle,gap_x,gap_y,font_size FROM watermark_rules WHERE workspace_id=? AND node_id=?`,
		wsID, nodeID).Scan(&r.Mode, &text, &op, &pv, &sh, &dl, &ang, &gx, &gy, &fs)
	if err != nil {
		return nil, false
	}
	if text.Valid && text.String != "" {
		r.Text = &text.String
	}
	if op.Valid {
		r.Opacity = &op.Float64
	}
	if ang.Valid {
		r.Angle = &ang.Float64
	}
	ni := func(v sql.NullInt64) *int {
		if !v.Valid {
			return nil
		}
		x := int(v.Int64)
		return &x
	}
	r.GapX, r.GapY, r.FontSize = ni(gx), ni(gy), ni(fs)
	b := func(v sql.NullInt64) *bool {
		if !v.Valid {
			return nil
		}
		x := v.Int64 == 1
		return &x
	}
	r.OnPreview, r.OnShare, r.OnDownload = b(pv), b(sh), b(dl)
	return &r, true
}

// effectiveWMRule 返回对某节点生效的规则及其来源（"folder"/"workspace"/""），
// 查找顺序：节点自身及各级父目录 → 空间 → 无（回落租户默认）。
func (a *App) effectiveWMRule(nodeID string) (rule *wmRule, source, sourceNode string) {
	var wsID string
	if err := a.Store.DB.QueryRow(`SELECT workspace_id FROM nodes WHERE id=?`, nodeID).Scan(&wsID); err != nil {
		return nil, "", ""
	}
	cur := nodeID
	for i := 0; i < 64 && cur != ""; i++ {
		if r, ok := a.loadWMRule(wsID, cur); ok {
			return r, "folder", cur
		}
		var parent sql.NullString
		if err := a.Store.DB.QueryRow(`SELECT parent_id FROM nodes WHERE id=?`, cur).Scan(&parent); err != nil || !parent.Valid {
			break
		}
		cur = parent.String
	}
	if r, ok := a.loadWMRule(wsID, ""); ok {
		return r, "workspace", ""
	}
	return nil, "", ""
}

// applyWMRule 把规则叠加到基础（租户）策略之上，并重新渲染文案。
func (a *App) applyWMRule(base watermarkPolicy, r *wmRule, userID string) watermarkPolicy {
	if r == nil {
		return base
	}
	p := base
	if r.Mode == "off" {
		p.Enabled = false
		return p
	}
	p.Enabled = true
	if r.Text != nil {
		p.Text = *r.Text
	}
	if r.Opacity != nil {
		p.Opacity = *r.Opacity
	}
	if r.Angle != nil {
		p.Angle = *r.Angle
	}
	if r.GapX != nil {
		p.GapX = *r.GapX
	}
	if r.GapY != nil {
		p.GapY = *r.GapY
	}
	if r.FontSize != nil {
		p.FontSize = *r.FontSize
	}
	p = p.withStyle(p.style())
	if r.OnPreview != nil {
		p.OnPreview = *r.OnPreview
	}
	if r.OnShare != nil {
		p.OnShare = *r.OnShare
	}
	if r.OnDownload != nil {
		p.OnDownload = *r.OnDownload
	}
	var email, name string
	_ = a.Store.DB.QueryRow(`SELECT email,display_name FROM users WHERE id=?`, userID).Scan(&email, &name)
	if name == "" && strings.HasPrefix(userID, "share:") {
		name, email = "外链访客", "share@link"
	}
	p.Rendered = a.renderWatermarkText(p.Text, name, email)
	return p
}

// watermarkForNode 计算某个文件/目录对当前用户实际生效的水印。
func (a *App) watermarkForNode(tenantID, userID, nodeID string) watermarkPolicy {
	base := a.watermarkForUser(tenantID, userID)
	r, _, _ := a.effectiveWMRule(nodeID)
	return a.applyWMRule(base, r, userID)
}

func (a *App) handleGetPolicies(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	wm, share, text, opacity, onPrev, onShare, onDL := a.loadTenantPolicy(c.TenantID)
	var email, name string
	_ = a.Store.DB.QueryRow(`SELECT email,display_name FROM users WHERE id=?`, c.UserID).Scan(&email, &name)
	writeJSON(w, 200, map[string]any{
		"share_links_enabled": share == 1,
		"watermark": watermarkPolicy{
			Enabled:    wm == 1,
			Text:       text,
			Opacity:    opacity,
			OnPreview:  onPrev == 1,
			OnShare:    onShare == 1,
			OnDownload: onDL == 1,
			Rendered:   a.renderWatermarkText(text, name, email),
		}.withStyle(a.loadTenantWMStyle(c.TenantID)),
	})
}

func (a *App) handleUpdatePolicies(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	if !a.requireTenantAdmin(c) {
		writeErr(w, 403, "admin only")
		return
	}
	var req struct {
		ShareLinksEnabled   *bool    `json:"share_links_enabled"`
		WatermarkEnabled    *bool    `json:"watermark_enabled"`
		WatermarkText       *string  `json:"watermark_text"`
		WatermarkOpacity    *float64 `json:"watermark_opacity"`
		WatermarkAngle      *float64 `json:"watermark_angle"`
		WatermarkGapX       *int     `json:"watermark_gap_x"`
		WatermarkGapY       *int     `json:"watermark_gap_y"`
		WatermarkFontSize   *int     `json:"watermark_font_size"`
		WatermarkOnPreview  *bool    `json:"watermark_on_preview"`
		WatermarkOnShare    *bool    `json:"watermark_on_share"`
		WatermarkOnDownload *bool    `json:"watermark_on_download"`
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, 400, "invalid")
		return
	}
	var n int
	_ = a.Store.DB.QueryRow(`SELECT COUNT(1) FROM tenant_settings WHERE tenant_id=?`, c.TenantID).Scan(&n)
	if n == 0 {
		_, _ = a.Store.DB.Exec(`INSERT INTO tenant_settings(tenant_id,watermark_enabled,share_links_enabled,settings_json,watermark_text,watermark_opacity,watermark_on_preview,watermark_on_share,watermark_on_download)
			VALUES(?,?,?,?,?,?,?,?,?)`, c.TenantID, 1, 1, `{}`, "{display_name} {email}", 0.12, 1, 1, 0)
	}
	if req.ShareLinksEnabled != nil {
		v := 0
		if *req.ShareLinksEnabled {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET share_links_enabled=? WHERE tenant_id=?`, v, c.TenantID)
	}
	if req.WatermarkEnabled != nil {
		v := 0
		if *req.WatermarkEnabled {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_enabled=? WHERE tenant_id=?`, v, c.TenantID)
	}
	if req.WatermarkText != nil {
		t := strings.TrimSpace(*req.WatermarkText)
		if t == "" {
			t = "{display_name} {email}"
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_text=? WHERE tenant_id=?`, t, c.TenantID)
	}
	if req.WatermarkOpacity != nil {
		op := *req.WatermarkOpacity
		if op <= 0 || op > 1 {
			op = 0.12
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_opacity=? WHERE tenant_id=?`, op, c.TenantID)
	}
	if req.WatermarkAngle != nil {
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_angle=? WHERE tenant_id=?`, normAngle(*req.WatermarkAngle), c.TenantID)
	}
	if req.WatermarkGapX != nil {
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_gap_x=? WHERE tenant_id=?`, clampInt(*req.WatermarkGapX, 0, wmMaxGap), c.TenantID)
	}
	if req.WatermarkGapY != nil {
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_gap_y=? WHERE tenant_id=?`, clampInt(*req.WatermarkGapY, 0, wmMaxGap), c.TenantID)
	}
	if req.WatermarkFontSize != nil {
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_font_size=? WHERE tenant_id=?`, clampInt(*req.WatermarkFontSize, wmMinFont, wmMaxFont), c.TenantID)
	}
	if req.WatermarkOnPreview != nil {
		v := 0
		if *req.WatermarkOnPreview {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_on_preview=? WHERE tenant_id=?`, v, c.TenantID)
	}
	if req.WatermarkOnShare != nil {
		v := 0
		if *req.WatermarkOnShare {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_on_share=? WHERE tenant_id=?`, v, c.TenantID)
	}
	if req.WatermarkOnDownload != nil {
		v := 0
		if *req.WatermarkOnDownload {
			v = 1
		}
		_, _ = a.Store.DB.Exec(`UPDATE tenant_settings SET watermark_on_download=? WHERE tenant_id=?`, v, c.TenantID)
	}
	a.audit(c.TenantID, c.UserID, "policy.update", "tenant", c.TenantID, "")
	a.handleGetPolicies(w, r)
}

func (a *App) workspaceAllowsShare(nodeID string) bool {
	var allow int
	err := a.Store.DB.QueryRow(`SELECT COALESCE(w.allow_share_links,1) FROM nodes n JOIN workspaces w ON w.id=n.workspace_id WHERE n.id=?`, nodeID).Scan(&allow)
	if err != nil {
		return true
	}
	return allow == 1
}

var _ = store.Now
