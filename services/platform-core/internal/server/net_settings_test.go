package server_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fasteda/drive/internal/server"
)

func TestRememberMeCookie(t *testing.T) {
	_, ts, cfg := newTestApp(t, nil)
	code, _, hdr := doJSON(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email": cfg.AdminEmail, "password": cfg.AdminPassword, "remember": true,
	})
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	ck := hdr.Get("Set-Cookie")
	if !strings.Contains(ck, "fasteda_session=") || !strings.Contains(ck, "HttpOnly") || !strings.Contains(ck, "Max-Age=2592000") {
		t.Fatalf("remember cookie: %s", ck)
	}

	code, _, hdr = doJSON(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email": cfg.AdminEmail, "password": cfg.AdminPassword, "remember": false,
	})
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	ck = hdr.Get("Set-Cookie")
	if !strings.Contains(ck, "fasteda_session=") || !strings.Contains(ck, "HttpOnly") || strings.Contains(ck, "Max-Age=") {
		t.Fatalf("session cookie: %s", ck)
	}
}

func TestServerSettingsAPI(t *testing.T) {
	app, ts, cfg := newTestApp(t, nil)
	_, lg, _ := doJSON(t, "POST", ts.URL+"/api/v1/auth/login", "", map[string]any{
		"email": cfg.AdminEmail, "password": cfg.AdminPassword,
	})
	tok := lg["token"].(string)

	code, view, _ := doJSON(t, "GET", ts.URL+"/api/v1/admin/server-settings", tok, nil)
	if code != 200 || view["public_url"] != "http://test" {
		t.Fatalf("get %d %#v", code, view)
	}
	if code, _, _ := doJSON(t, "GET", ts.URL+"/api/v1/admin/server-settings", "", nil); code != 401 {
		t.Fatalf("anon %d", code)
	}

	code, bad, _ := doJSON(t, "PUT", ts.URL+"/api/v1/admin/server-settings", tok, map[string]any{
		"port": 443, "lets_encrypt": true,
	})
	if code != 400 || !strings.Contains(bad["error"].(string), "域名") {
		t.Fatalf("le without domain: %d %#v", code, bad)
	}
	code, bad, _ = doJSON(t, "PUT", ts.URL+"/api/v1/admin/server-settings", tok, map[string]any{
		"port": 443, "domain": "https://files.example.com", "lets_encrypt": true,
	})
	if code != 400 {
		t.Fatalf("bad domain %d %#v", code, bad)
	}

	code, saved, _ := doJSON(t, "PUT", ts.URL+"/api/v1/admin/server-settings", tok, map[string]any{
		"host": "127.0.0.1", "port": 19091, "domain": "", "lets_encrypt": false,
	})
	if code != 200 || saved["applied"] != false || saved["public_url"] != "http://127.0.0.1:19091" {
		t.Fatalf("save %d %#v", code, saved)
	}

	code, saved, _ = doJSON(t, "PUT", ts.URL+"/api/v1/admin/server-settings", tok, map[string]any{
		"port": 443, "domain": "files.example.com", "lets_encrypt": true, "acme_email": "ops@example.com",
	})
	if code != 200 || saved["public_url"] != "https://files.example.com" || saved["applied"] != false || saved["host"] != "0.0.0.0" {
		t.Fatalf("le save %d %#v", code, saved)
	}

	cfg2 := cfg
	cfg2.Listen = "127.0.0.1:1"
	cfg2.PublicURL = "http://127.0.0.1:1"
	app2, err := server.New(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer app2.Close()
	ts2 := httptest.NewServer(app2.Handler())
	defer ts2.Close()
	code, view, _ = doJSON(t, "GET", ts2.URL+"/api/v1/admin/server-settings", tok, nil)
	if code != 200 || view["public_url"] != "https://files.example.com" || view["lets_encrypt"] != true {
		t.Fatalf("reloaded %d %#v", code, view)
	}
	_ = app
}
