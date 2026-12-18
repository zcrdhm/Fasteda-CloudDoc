package server_test

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/fasteda/drive/internal/config"
	"github.com/fasteda/drive/internal/server"
)

func TestFirstRunWebSetupFlow(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.DatabaseURL = "sqlite://" + filepath.Join(dir, "fasteda.db")
	cfg.JWTSecret = "setup-test-secret-0123456789abcdef"
	cfg.Office.JWTSecret = "setup-office-secret-0123456789"
	cfg.AdminEmail = "admin@company.local"
	cfg.AdminPassword = "" // empty -> enter web setup mode

	app, err := server.New(cfg)
	if err != nil {
		t.Fatalf("New with empty AdminPassword should succeed: %v", err)
	}
	ts := httptest.NewServer(app.Handler())
	defer ts.Close()
	defer app.Close()

	// 1. Before init: needs_setup = true
	code, st, _ := doJSON(t, "GET", ts.URL+"/api/v1/setup/status", "", nil)
	if code != 200 || st["needs_setup"] != true || st["default_email"] != "admin@company.local" {
		t.Fatalf("expected needs_setup=true, got %d %v", code, st)
	}

	// 2. Weak password rejected
	code, _, _ = doJSON(t, "POST", ts.URL+"/api/v1/setup/init", "", map[string]any{
		"email": "ops@company.local", "password": "short",
	})
	if code != 400 {
		t.Fatalf("expected 400 for short password, got %d", code)
	}

	// 3. Valid setup initializes admin & returns session token
	code, out, _ := doJSON(t, "POST", ts.URL+"/api/v1/setup/init", "", map[string]any{
		"email": "ops@company.local", "display_name": "系统管理员", "password": "StrongPass123!", "org_name": "Fasteda Corp",
	})
	if code != 200 || out["token"] == "" {
		t.Fatalf("setup init failed: %d %v", code, out)
	}
	tok := out["token"].(string)

	// 4. Token works and user is admin
	code, me, _ := doJSON(t, "GET", ts.URL+"/api/v1/me", tok, nil)
	if code != 200 || me["is_admin"] != true || me["email"] != "ops@company.local" {
		t.Fatalf("expected admin /me, got %d %v", code, me)
	}

	// 5. After init: needs_setup = false and setup/init is permanently locked (409)
	code, st, _ = doJSON(t, "GET", ts.URL+"/api/v1/setup/status", "", nil)
	if code != 200 || st["needs_setup"] != false {
		t.Fatalf("expected needs_setup=false, got %d %v", code, st)
	}
	if _, leaked := st["default_email"]; leaked {
		t.Fatalf("default_email should not be returned after setup")
	}
	code, _, _ = doJSON(t, "POST", ts.URL+"/api/v1/setup/init", "", map[string]any{
		"email": "hacker@evil.local", "password": "StrongPass123!",
	})
	if code != 409 {
		t.Fatalf("expected 409 on second setup/init, got %d", code)
	}

	// 6. Restarting against same DB with empty AdminPassword keeps setup done
	app.Close()
	app2, err := server.New(cfg)
	if err != nil {
		t.Fatalf("restart New failed: %v", err)
	}
	defer app2.Close()
	ts2 := httptest.NewServer(app2.Handler())
	defer ts2.Close()
	code, st, _ = doJSON(t, "GET", ts2.URL+"/api/v1/setup/status", "", nil)
	if code != 200 || st["needs_setup"] != false {
		t.Fatalf("expected needs_setup=false after restart, got %d %v", code, st)
	}
}
