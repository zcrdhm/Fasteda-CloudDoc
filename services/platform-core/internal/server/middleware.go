package server

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fasteda/drive/internal/authutil"
)

// 默认策略：不含 unsafe-eval，也不再对所有资源放开 unsafe-inline。
// script-src / style-src 仍需要 'unsafe-inline'：网页是单文件，页内脚本与 onclick 等内联事件属性无法用哈希或 nonce 覆盖。
const cspBase = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline'; " +
	"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
	"font-src 'self' data: https://fonts.gstatic.com; " +
	"img-src 'self' data: blob:; media-src 'self' blob:; " +
	"connect-src 'self'; worker-src 'self' blob:; frame-src 'self'; " +
	"object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'self'"

// Office 编辑器页面与运行时（OnlyOffice SDK / x2t WebAssembly）需要 eval 和 WASM，并可能嵌入外部 Document Server，
// 只对这些路径保留宽松策略。
const cspOffice = "default-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob: https://fonts.googleapis.com https://fonts.gstatic.com; " +
	"script-src 'self' 'unsafe-inline' 'unsafe-eval' 'wasm-unsafe-eval' blob:; worker-src 'self' blob:; " +
	"frame-src *; connect-src *; frame-ancestors 'self'"

var officeCSPPrefixes = []string{"/office-runtime/", "/office-builtin/", "/office-web/", "/office-wasm/", "/office-collabora/", "/office/", "/wopi/"}

func cspFor(path string) string {
	for _, p := range officeCSPPrefixes {
		if strings.HasPrefix(path, p) {
			return cspOffice
		}
	}
	return cspBase
}

func (a *App) securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Content-Security-Policy", cspFor(r.URL.Path))
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

type loginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{attempts: make(map[string][]time.Time)}
}

const (
	loginRateWindow = 5 * time.Minute
	loginRateMax    = 10
)

func (l *loginRateLimiter) allow(key string) bool {
	if l == nil || key == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-loginRateWindow)
	arr := l.attempts[key]
	kept := arr[:0]
	for _, t := range arr {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.attempts, key)
		return true
	}
	l.attempts[key] = kept
	return len(kept) < loginRateMax
}

func (l *loginRateLimiter) recordFailure(key string) {
	if l == nil || key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := time.Now().Add(-loginRateWindow)
	arr := l.attempts[key]
	kept := arr[:0]
	for _, t := range arr {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	l.attempts[key] = append(kept, time.Now())
}

func (l *loginRateLimiter) reset(key string) {
	if l == nil || key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func isShareAllowedRoute(method, path string) bool {
	if !strings.HasPrefix(path, "/api/v1/nodes/") {
		return false
	}
	rest := strings.TrimPrefix(path, "/api/v1/nodes/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || parts[0] == "" || parts[0] == "batch" {
		return false
	}
	switch len(parts) {
	case 1:
		return method == http.MethodGet
	case 2:
		switch parts[1] {
		case "children", "download", "preview", "revisions":
			return method == http.MethodGet
		case "sheet", "text":
			return method == http.MethodGet || method == http.MethodPut
		default:
			return false
		}
	case 3:
		if parts[1] == "office" && parts[2] == "session" {
			return method == http.MethodPost
		}
		if parts[1] == "office" && parts[2] == "presence" {
			return method == http.MethodPost
		}
		// 读写外链 WASM 保存；只读会话在 handler 内再拒绝
		if parts[1] == "office" && parts[2] == "content" {
			return method == http.MethodPut
		}
		return false
	case 4:
		if parts[1] == "revisions" && parts[3] == "download" {
			return method == http.MethodGet
		}
		// 外链内嵌 PDF 预览的分页图片（handlePDFPage 内部再做 effectivePerm 校验）
		if parts[1] == "pdf" && parts[2] == "pages" {
			return method == http.MethodGet
		}
		return false
	default:
		return false
	}
}

func (a *App) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := a.userFromRequest(r)
		if err != nil {
			// 在线编辑页（文本编辑器）没有登录 Cookie 时，凭编辑会话 ?session= 访问
			if ec := a.editSessionClaims(r); ec != nil {
				c, err = ec, nil
			}
		}
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if c.ShareMode && !isShareAllowedRoute(r.Method, r.URL.Path) {
			writeErr(w, http.StatusForbidden, "share session not allowed on this endpoint")
			return
		}
		ctx := context.WithValue(r.Context(), claimsKey, c)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *App) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return a.authMiddleware(http.HandlerFunc(next)).ServeHTTP
}

func claims(r *http.Request) *authutil.Claims {
	c, _ := r.Context().Value(claimsKey).(*authutil.Claims)
	return c
}

// editSessionClaims 让在线编辑会话（office_edit_sessions）可以作为凭证访问文本编辑接口与编辑在场接口。
// 外链编辑会话以 share:<id> 身份换算为外链 claims，仍受外链权限、有效期与撤销状态约束；
// 普通用户会话仍按该用户的真实权限检查。只对 /text 与 /office/presence 生效。
func (a *App) editSessionClaims(r *http.Request) *authutil.Claims {
	sess := r.URL.Query().Get("session")
	if sess == "" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/nodes/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		return nil
	}
	nodeID := parts[0]
	okPath := (len(parts) == 2 && parts[1] == "text") || (len(parts) == 3 && parts[1] == "office" && parts[2] == "presence")
	if !okPath {
		return nil
	}
	var userID, perm, exp string
	if err := a.Store.DB.QueryRow(`SELECT user_id,permission,expires_at FROM office_edit_sessions WHERE id=? AND node_id=?`,
		sess, nodeID).Scan(&userID, &perm, &exp); err != nil || isSessionExpired(exp) {
		return nil
	}
	if r.Method == http.MethodPut && perm != "edit" {
		return nil
	}
	if strings.HasPrefix(userID, "share:") {
		shareID := strings.TrimPrefix(userID, "share:")
		var tenantID, shareNode, sharePerm string
		if err := a.Store.DB.QueryRow(`SELECT tenant_id,node_id,permission FROM share_links WHERE id=?`, shareID).
			Scan(&tenantID, &shareNode, &sharePerm); err != nil || shareNode != nodeID {
			return nil
		}
		return &authutil.Claims{UserID: userID, TenantID: tenantID, Email: "share@link", ShareMode: true,
			SharePerm: sharePerm, ShareID: shareID, ShareNodeID: nodeID}
	}
	var tenantID, email string
	if err := a.Store.DB.QueryRow(`SELECT tenant_id,COALESCE(email,'') FROM users WHERE id=?`, userID).Scan(&tenantID, &email); err != nil {
		return nil
	}
	return &authutil.Claims{UserID: userID, TenantID: tenantID, Email: email}
}
