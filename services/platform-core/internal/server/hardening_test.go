package server_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/fasteda/drive/internal/config"
	"github.com/fasteda/drive/internal/version"
)

func TestDefaultOfficeProviderIsBuiltin(t *testing.T) {
	if p := config.Default().Office.Provider; p != "builtin" {
		t.Fatalf("default office provider should be builtin (matches installer + decisions), got %q", p)
	}
}

func TestHealthReportsVersionAndBuild(t *testing.T) {
	_, srv, _ := newTestApp(t, nil)
	code, out, _ := doJSON(t, "GET", srv.URL+"/healthz", "", nil)
	if code != 200 || out["version"] != version.Version || out["build"] != version.BuildID {
		t.Fatalf("health should expose version/build: %d %v", code, out)
	}
}

func TestCSPTightenedExceptOfficeEditors(t *testing.T) {
	_, srv, _ := newTestApp(t, nil)
	csp := func(path string) string {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.Header.Get("Content-Security-Policy")
	}
	for _, p := range []string{"/", "/healthz", "/api/v1/setup/status", "/share/nope"} {
		c := csp(p)
		if c == "" || strings.Contains(c, "unsafe-eval") || strings.Contains(c, "default-src 'self' 'unsafe-inline'") {
			t.Fatalf("%s: CSP must not allow unsafe-eval / blanket unsafe-inline: %q", p, c)
		}
		if !strings.Contains(c, "object-src 'none'") || !strings.Contains(c, "base-uri 'self'") {
			t.Fatalf("%s: CSP missing object-src/base-uri: %q", p, c)
		}
	}
	for _, p := range []string{"/office-runtime/x.js", "/office-wasm/x", "/office-builtin/x"} {
		if c := csp(p); !strings.Contains(c, "unsafe-eval") || !strings.Contains(c, "wasm-unsafe-eval") {
			t.Fatalf("%s: office editor CSP must keep eval/wasm: %q", p, c)
		}
	}
}

func TestMockDirectoryHasNoHardcodedPassword(t *testing.T) {
	// 未指定密码：随机生成，写死的旧演示口令不可用。
	_, srv, cfg := newTestApp(t, func(c *config.Config) { c.MockDirectoryEnable = true })
	_, lg, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	code, conn, _ := doJSON(t, "POST", srv.URL+"/api/v1/directory-connectors", adm, map[string]any{"type": "windows_ad", "host": "mock-ad.local"})
	if code != 201 {
		t.Fatalf("create connector: %d %v", code, conn)
	}
	for _, pw := range []string{"AdPass123!", "IpaPass123!", ""} {
		c, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login/directory", "", map[string]any{"connector_id": conn["id"], "username": "ad.user", "password": pw})
		if c == 200 {
			t.Fatalf("mock directory accepted a guessable password %q", pw)
		}
	}
	// 指定密码：正常可用。
	_, srv2, cfg2 := newTestApp(t, func(c *config.Config) { c.MockDirectoryEnable = true; c.MockDirectoryPassword = "Chosen-Pass-77!" })
	_, lg2, _ := doJSON(t, "POST", srv2.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg2.AdminEmail, "password": cfg2.AdminPassword})
	_, conn2, _ := doJSON(t, "POST", srv2.URL+"/api/v1/directory-connectors", lg2["token"].(string), map[string]any{"type": "windows_ad", "host": "mock-ad.local"})
	if c, out, _ := doJSON(t, "POST", srv2.URL+"/api/v1/auth/login/directory", "", map[string]any{"connector_id": conn2["id"], "username": "ad.user", "password": "Chosen-Pass-77!"}); c != 200 {
		t.Fatalf("configured mock password should log in: %d %v", c, out)
	}
}

func TestMySessionsListAndRevoke(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	login := func() string {
		code, out, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
		if code != 200 {
			t.Fatalf("login: %d %v", code, out)
		}
		return out["token"].(string)
	}
	a, b, c := login(), login(), login()

	code, out, _ := doJSON(t, "GET", srv.URL+"/api/v1/me/sessions", a, nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 3 {
		t.Fatalf("expected 3 sessions: %d %v", code, out)
	}
	cur := 0
	var otherID string
	for _, it := range items {
		m := it.(map[string]any)
		if m["current"] == true {
			cur++
		} else if otherID == "" {
			otherID = m["id"].(string)
		}
		if _, leaked := m["token_hash"]; leaked {
			t.Fatal("token hash must not be exposed")
		}
	}
	if cur != 1 {
		t.Fatalf("exactly one session should be current, got %d", cur)
	}

	// 注销指定的另一个会话
	if code, _, _ := doJSON(t, "DELETE", srv.URL+"/api/v1/me/sessions/"+otherID, a, nil); code != 200 {
		t.Fatalf("revoke one: %d", code)
	}
	if code, _, _ := doJSON(t, "DELETE", srv.URL+"/api/v1/me/sessions/"+otherID, a, nil); code != 404 {
		t.Fatalf("revoking twice should 404, got %d", code)
	}

	// 注销其他全部：a 仍可用，b / c 失效（其中一个已在上一步被注销）
	code, rv, _ := doJSON(t, "POST", srv.URL+"/api/v1/me/sessions/revoke-others", a, nil)
	if code != 200 || rv["revoked"].(float64) != 1 {
		t.Fatalf("revoke-others: %d %v", code, rv)
	}
	if code, _, _ := doJSON(t, "GET", srv.URL+"/api/v1/me", a, nil); code != 200 {
		t.Fatalf("current session must stay valid: %d", code)
	}
	for name, tok := range map[string]string{"b": b, "c": c} {
		if code, _, _ := doJSON(t, "GET", srv.URL+"/api/v1/me", tok, nil); code != 401 {
			t.Fatalf("session %s should be revoked, got %d", name, code)
		}
	}
	// 只能操作自己的会话
	_, lg2, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/users", a, map[string]any{"email": "s2@test.local", "display_name": "s2", "password": "UserPass123!"})
	_ = lg2
	_, o2, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": "s2@test.local", "password": "UserPass123!"})
	t2 := o2["token"].(string)
	_, mine, _ := doJSON(t, "GET", srv.URL+"/api/v1/me/sessions", a, nil)
	adminSess := mine["items"].([]any)[0].(map[string]any)["id"].(string)
	if code, _, _ := doJSON(t, "DELETE", srv.URL+"/api/v1/me/sessions/"+adminSess, t2, nil); code != 404 {
		t.Fatalf("must not revoke someone else's session, got %d", code)
	}
	// 未登录
	if code, _, _ := doJSON(t, "GET", srv.URL+"/api/v1/me/sessions", "", nil); code != 401 {
		t.Fatalf("anonymous should be 401, got %d", code)
	}
}
