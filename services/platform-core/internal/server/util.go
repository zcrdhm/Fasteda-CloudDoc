package server

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/authutil"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func writeFile(path string, b []byte) error {
	return os.WriteFile(path, b, 0o644)
}

func readJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

const sessionCookieName = "fasteda_session"

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	return ""
}

func bearerOrCookie(r *http.Request) string {
	if tok := bearer(r); tok != "" {
		return tok
	}
	if ck, err := r.Cookie(sessionCookieName); err == nil && ck.Value != "" {
		return ck.Value
	}
	return ""
}

// setSessionCookie 写入 HttpOnly 会话。ttl 为 0 时不设置 Max-Age，关闭浏览器后失效。
func setSessionCookie(w http.ResponseWriter, r *http.Request, tok string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

type ctxKey int

const claimsKey ctxKey = 1

func (a *App) userFromRequest(r *http.Request) (*authutil.Claims, error) {
	tok := bearerOrCookie(r)
	if tok == "" {
		return nil, errUnauthorized
	}
	// API token
	th := authutil.SHA256Hex(tok)
	var userID, tenantID, email string
	var exp sql.NullString
	err := a.Store.DB.QueryRow(`SELECT u.id,u.tenant_id,u.email,t.expires_at FROM api_tokens t JOIN users u ON u.id=t.user_id WHERE t.token_hash=? AND t.revoked=0 AND COALESCE(u.disabled,0)=0`, th).
		Scan(&userID, &tenantID, &email, &exp)
	if err == nil {
		if exp.Valid && exp.String != "" && isSessionExpired(exp.String) {
			return nil, errUnauthorized
		}
		return &authutil.Claims{UserID: userID, TenantID: tenantID, Email: email}, nil
	}
	c, err := authutil.ParseJWT(a.Cfg.JWTSecret, tok)
	if err != nil {
		return nil, err
	}
	if !c.ShareMode {
		var sessExp string
		var disabled int
		err = a.Store.DB.QueryRow(
			`SELECT s.expires_at, COALESCE(u.disabled,0) FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=? AND s.user_id=?`,
			th, c.UserID,
		).Scan(&sessExp, &disabled)
		if err != nil || disabled == 1 || isSessionExpired(sessExp) {
			return nil, errUnauthorized
		}
	}
	return c, nil
}

type simpleError string

func (e simpleError) Error() string { return string(e) }

const errUnauthorized = simpleError("unauthorized")

func readAllLimited(r io.Reader, n int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, n))
}
