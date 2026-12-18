package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/config"
	"github.com/fasteda/drive/internal/officeoo"
	"github.com/fasteda/drive/internal/server"
	"github.com/fasteda/drive/internal/store"
	"golang.org/x/crypto/bcrypt"
)

func newTestApp(t *testing.T, mod func(*config.Config)) (*server.App, *httptest.Server, config.Config) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.DatabaseURL = "sqlite://" + filepath.Join(dir, "t.db")
	cfg.Listen = "127.0.0.1:0"
	cfg.PublicURL = "http://test"
	cfg.JWTSecret = "unit-test-secret-0123456789abcdef"
	cfg.AdminEmail = "admin@test.local"
	cfg.AdminPassword = "AdminPass123!"
	cfg.Office.Provider = "builtin"
	cfg.Office.DSURL = "http://127.0.0.1:8088"
	cfg.Office.JWTSecret = "office-test-secret-0123456789"
	if mod != nil {
		mod(&cfg)
	}
	app, err := server.New(cfg)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(app.Handler())
	t.Cleanup(func() {
		ts.Close()
		_ = app.Close()
	})
	return app, ts, cfg
}

func doJSON(t *testing.T, method, url, token string, body any) (int, map[string]any, http.Header) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, url, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out, resp.Header
}

func uploadFile(t *testing.T, tsURL, tok, parentID, name string, content []byte) string {
	t.Helper()
	h := sha256Hex(content)
	up := postJSON(t, tsURL+"/api/v1/nodes/"+parentID+"/uploads", tok, map[string]any{
		"filename": name, "size": len(content), "content_hash": h,
	})
	uploadID := up["upload_id"].(string)
	req, _ := http.NewRequest(http.MethodPut, tsURL+"/api/v1/uploads/"+uploadID+"/blob?token="+up["upload_token"].(string), bytes.NewReader(content))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("put blob failed: %v %v", err, resp)
	}
	resp.Body.Close()
	done := postJSON(t, tsURL+"/api/v1/uploads/"+uploadID+"/complete", tok, map[string]any{})
	return done["id"].(string)
}

func TestS1S2S3_ShareScopeSearchACLAndWhitelist(t *testing.T) {
	_, ts, cfg := newTestApp(t, func(c *config.Config) {
		c.AllowOpenRegister = true
	})

	// Admin in tenant 1
	atok := postJSON(t, ts.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})["token"].(string)
	me := getJSON(t, ts.URL+"/api/v1/me", atok)
	ws := me["workspaces"].([]any)[0].(map[string]any)
	root := ws["root_id"].(string)

	// Create two folders + files in tenant 1
	fShared := postJSON(t, ts.URL+"/api/v1/nodes/"+root+"/mkdir", atok, map[string]any{"name": "shared_dir"})["id"].(string)
	fSecret := postJSON(t, ts.URL+"/api/v1/nodes/"+root+"/mkdir", atok, map[string]any{"name": "secret_dir"})["id"].(string)
	fileA := uploadFile(t, ts.URL, atok, fShared, "public_doc.txt", []byte("shared content"))
	fileB := uploadFile(t, ts.URL, atok, fSecret, "secret_doc.txt", []byte("top secret"))

	// Create tenant 2 user & file
	reg2 := postJSON(t, ts.URL+"/api/v1/auth/register", "", map[string]any{"email": "other@t2.local", "password": "OtherPass123!", "display_name": "T2"})
	t2tok := reg2["token"].(string)
	me2 := getJSON(t, ts.URL+"/api/v1/me", t2tok)
	root2 := me2["workspaces"].([]any)[0].(map[string]any)["root_id"].(string)
	fileT2 := uploadFile(t, ts.URL, t2tok, root2, "t2_doc.txt", []byte("tenant 2"))

	// S1: File share link (allow_download=false)
	sh := postJSON(t, ts.URL+"/api/v1/nodes/"+fileA+"/shares", atok, map[string]any{
		"permission": "view", "allow_download": false, "expire_hours": 24,
	})
	opened := postJSON(t, ts.URL+"/api/v1/shares/"+sh["token"].(string)+"/open", "", map[string]any{})
	shareTok := opened["token"].(string)

	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileA, shareTok); code != 200 {
		t.Fatalf("S1: share token view own file want 200 got %d", code)
	}
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileA+"/download", shareTok); code != 403 {
		t.Fatalf("S1: share token download denied want 403 got %d", code)
	}
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileB, shareTok); code != 403 {
		t.Fatalf("S1: share token access OTHER file in same tenant want 403 got %d", code)
	}
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileT2, shareTok); code != 403 {
		t.Fatalf("S1: share token access OTHER tenant file want 403 got %d", code)
	}

	// S1: Folder share link allows subtree child, denies sibling
	fsh := postJSON(t, ts.URL+"/api/v1/nodes/"+fShared+"/shares", atok, map[string]any{
		"permission": "view", "allow_download": true, "expire_hours": 24,
	})
	fShareTok := postJSON(t, ts.URL+"/api/v1/shares/"+fsh["token"].(string)+"/open", "", map[string]any{})["token"].(string)
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileA, fShareTok); code != 200 {
		t.Fatalf("S1: folder share access subtree child want 200 got %d", code)
	}
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileB, fShareTok); code != 403 {
		t.Fatalf("S1: folder share access sibling want 403 got %d", code)
	}

	// S3: Share token cannot call tenant-level endpoints
	for _, ep := range []struct{ m, p string }{
		{http.MethodGet, "/api/v1/audit"},
		{http.MethodGet, "/api/v1/users/search?q=a"},
		{http.MethodGet, "/api/v1/admin/users"},
		{http.MethodPost, "/api/v1/api-tokens"},
		{http.MethodGet, "/api/v1/me"},
	} {
		code, _, _ := doJSON(t, ep.m, ts.URL+ep.p, shareTok, map[string]any{"name": "x"})
		if code != 403 && code != 401 {
			t.Fatalf("S3: share token on %s %s want 401/403 got %d", ep.m, ep.p, code)
		}
	}

	// S2: Member with ACL only on fShared cannot see fSecret via children?q= or workspace search
	mem := postJSON(t, ts.URL+"/api/v1/admin/users", atok, map[string]any{
		"email": "member@test.local", "password": "MemberPass123!", "display_name": "Member",
	})
	memTok := postJSON(t, ts.URL+"/api/v1/auth/login", "", map[string]any{"email": "member@test.local", "password": "MemberPass123!"})["token"].(string)

	// Grant member view ONLY on fShared
	code, _, _ := doJSON(t, http.MethodPut, ts.URL+"/api/v1/nodes/"+fShared+"/acl", atok, map[string]any{
		"inherit_acl": true,
		"entries":     []map[string]any{{"principal_type": "user", "principal_id": mem["id"], "permission": "viewer"}},
	})
	if code != 200 {
		t.Fatalf("set acl got %d", code)
	}

	// Member cannot access unshared folder directly
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fSecret+"/children", memTok); code != 403 {
		t.Fatalf("S2: member unshared folder want 403 got %d", code)
	}
	// Member searching inside fShared must NOT leak secret_doc.txt
	res := getJSON(t, ts.URL+"/api/v1/nodes/"+fShared+"/children?q=secret", memTok)
	if items := res["items"].([]any); len(items) != 0 {
		t.Fatalf("S2: member search q leaked workspace-wide names: %v", items)
	}
	// Member cannot read tenant audit (S3 Suggested)
	if code := getStatus(t, ts.URL+"/api/v1/audit", memTok); code != 403 {
		t.Fatalf("S3: non-admin member audit want 403 got %d", code)
	}

	// M7: Share list must not return raw token or url; non-creator cannot revoke
	listShares := getJSON(t, ts.URL+"/api/v1/shares", atok)["items"].([]any)
	for _, it := range listShares {
		m := it.(map[string]any)
		if _, has := m["token"]; has {
			t.Fatalf("M7: list shares leaked raw token")
		}
		if _, has := m["public_url"]; has {
			t.Fatalf("M7: list shares leaked raw public_url")
		}
	}
	if code := postRaw(t, ts.URL+"/api/v1/shares/id/"+sh["id"].(string)+"/revoke", map[string]any{}, memTok); code != 403 {
		t.Fatalf("M7: non-creator revoke want 403 got %d", code)
	}

	// Revoke share -> share token immediately rejected
	postJSON(t, ts.URL+"/api/v1/shares/id/"+sh["id"].(string)+"/revoke", atok, map[string]any{})
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileA, shareTok); code != 403 {
		t.Fatalf("S1: revoked share token want 403 got %d", code)
	}
}

func TestS4S5S6_OfficeCallbackDefaultsAndHashValidation(t *testing.T) {
	// S5: Reject empty or default JWT secret
	badCfg := config.Default()
	badCfg.DataDir = t.TempDir()
	badCfg.DatabaseURL = "sqlite://" + filepath.Join(badCfg.DataDir, "bad.db")
	if _, err := server.New(badCfg); err == nil {
		t.Fatal("S5: expected server.New to reject empty JWTSecret")
	}
	if badCfg.MockDirectoryEnable {
		t.Fatal("S5: default MockDirectoryEnable must be false")
	}

	app, ts, cfg := newTestApp(t, nil)

	// S6: BlobPath validation
	if store.IsValidBlobHash("../etc/passwd") || store.IsValidBlobHash("short") || store.IsValidBlobHash("ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZ") {
		t.Fatal("S6: IsValidBlobHash accepted invalid hash")
	}
	if _, err := app.Store.SafeBlobPath("../escape"); err == nil {
		t.Fatal("S6: SafeBlobPath accepted traversal")
	}

	atok := postJSON(t, ts.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})["token"].(string)
	me := getJSON(t, ts.URL+"/api/v1/me", atok)
	ws := me["workspaces"].([]any)[0].(map[string]any)
	root := ws["root_id"].(string)
	wsID := ws["id"].(string)

	// S6: dedupe challenge and blob get reject invalid hash
	if code := postRaw(t, ts.URL+"/api/v1/nodes/"+root+"/dedupe/challenge", map[string]any{"content_hash": "../bad", "size": 10}, atok); code != 400 {
		t.Fatalf("S6: dedupe bad hash want 400 got %d", code)
	}
	if code := getStatus(t, ts.URL+"/api/v1/blobs/not-a-valid-hash", ""); code != 400 {
		t.Fatalf("S6: blob bad hash want 400 got %d", code)
	}

	// S4 & M4: Office callback with url requires valid DS JWT and allowed DSURL; expired session rejected
	fileID := uploadFile(t, ts.URL, atok, root, "note.txt", []byte("initial"))
	sess := postJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/office/session", atok, map[string]any{})
	sessID := sess["session_id"].(string)
	vk := sess["version_key"].(string)

	// Missing DS signature with url -> 403
	code := postRaw(t, ts.URL+"/api/v1/office/callback", map[string]any{
		"session_id": sessID, "node_id": fileID, "version_key": vk, "status": 2,
		"url": "http://127.0.0.1:8088/file.txt",
	})
	if code != 403 {
		t.Fatalf("S4: unsigned url callback want 403 got %d", code)
	}

	// Signed with DS JWT but disallowed host -> 403
	dsTok, _ := officeoo.SignConfig(cfg.Office.JWTSecret, map[string]any{"status": 2})
	code, _, _ = doJSON(t, http.MethodPost, ts.URL+"/api/v1/office/callback", dsTok, map[string]any{
		"session_id": sessID, "node_id": fileID, "version_key": vk, "status": 2,
		"url": "http://169.254.169.254/latest",
	})
	if code != 403 {
		t.Fatalf("S4: disallowed callback host want 403 got %d", code)
	}

	// M4: Builtin save updates quota used_bytes
	qBefore := getJSON(t, ts.URL+"/api/v1/quota?workspace_id="+wsID, atok)["used_bytes"].(float64)
	newText := "initial plus much longer updated office text content"
	postJSON(t, ts.URL+"/api/v1/office/callback", "", map[string]any{
		"session_id": sessID, "node_id": fileID, "version_key": vk, "status": 2, "content_base64": newText,
	})
	qAfter := getJSON(t, ts.URL+"/api/v1/quota?workspace_id="+wsID, atok)["used_bytes"].(float64)
	if int64(qAfter-qBefore) != int64(len(newText)-len("initial")) {
		t.Fatalf("M4: quota delta want %d got %v", len(newText)-len("initial"), qAfter-qBefore)
	}

	// S4 & M4: Expire session in DB -> office file, callback, WOPI all reject
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	_, _ = app.Store.DB.Exec(`UPDATE office_edit_sessions SET expires_at=? WHERE id=?`, past, sessID)
	if code := getStatus(t, ts.URL+"/api/v1/office/files/"+fileID+"?session="+sessID, ""); code != 403 {
		t.Fatalf("S4: expired office file want 403 got %d", code)
	}
	if code := getStatus(t, ts.URL+"/wopi/files/"+fileID+"?access_token="+sessID, ""); code != 401 {
		t.Fatalf("M4: expired wopi session want 401 got %d", code)
	}
}

func TestM1ToM10_HardeningAndConsistency(t *testing.T) {
	app, ts, cfg := newTestApp(t, nil)

	// M1: bcrypt cost >= DefaultCost
	h, err := authutil.HashPassword("TestPass123!")
	if err != nil {
		t.Fatal(err)
	}
	cost, err := bcrypt.Cost([]byte(h))
	if err != nil || cost < bcrypt.DefaultCost {
		t.Fatalf("M1: bcrypt cost want >=%d got %d", bcrypt.DefaultCost, cost)
	}

	// M5: Security headers on /healthz
	_, _, hdr := doJSON(t, http.MethodGet, ts.URL+"/healthz", "", nil)
	if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("X-Frame-Options") == "" || hdr.Get("Content-Security-Policy") == "" {
		t.Fatalf("M5: missing security headers: %v", hdr)
	}

	// M6: Open registration disabled by default
	if code := postRaw(t, ts.URL+"/api/v1/auth/register", map[string]any{"email": "new@x.local", "password": "Password123!"}); code != 403 {
		t.Fatalf("M6: open register when disabled want 403 got %d", code)
	}

	// Login
	tok := postJSON(t, ts.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})["token"].(string)
	me := getJSON(t, ts.URL+"/api/v1/me", tok)
	ws := me["workspaces"].([]any)[0].(map[string]any)
	root := ws["root_id"].(string)
	wsID := ws["id"].(string)

	// M9: mkdir rejects slash & backslash
	if code := postRaw(t, ts.URL+"/api/v1/nodes/"+root+"/mkdir", map[string]any{"name": "bad/name"}, tok); code != 400 {
		t.Fatalf("M9: mkdir slash want 400 got %d", code)
	}
	if code := postRaw(t, ts.URL+"/api/v1/nodes/"+root+"/mkdir", map[string]any{"name": `bad\name`}, tok); code != 400 {
		t.Fatalf("M9: mkdir backslash want 400 got %d", code)
	}

	// M10: sheet get on txt returns 415
	txtID := uploadFile(t, ts.URL, tok, root, "plain.txt", []byte("not a sheet"))
	if code := getStatus(t, ts.URL+"/api/v1/nodes/"+txtID+"/sheet", tok); code != 415 {
		t.Fatalf("M10: sheet get on txt want 415 got %d", code)
	}

	// M3: abandoned upload reserves quota, then expiry reclaims it & deletes sidecar
	up := postJSON(t, ts.URL+"/api/v1/nodes/"+root+"/uploads", tok, map[string]any{
		"filename": "abandoned.bin", "size": 4096,
	})
	upID := up["upload_id"].(string)
	tokFile := filepath.Join(cfg.DataDir, "uploads_"+upID+".tok")
	if _, err := os.Stat(tokFile); err != nil {
		t.Fatalf("M3: upload sidecar should exist immediately after init: %v", err)
	}
	q1 := getJSON(t, ts.URL+"/api/v1/quota?workspace_id="+wsID, tok)
	if int64(q1["reserved_bytes"].(float64)) != 4096 {
		t.Fatalf("M3: expected 4096 reserved, got %v", q1["reserved_bytes"])
	}
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	_, _ = app.Store.DB.Exec(`UPDATE upload_sessions SET expires_at=? WHERE id=?`, past, upID)
	q2 := getJSON(t, ts.URL+"/api/v1/quota?workspace_id="+wsID, tok)
	if int64(q2["reserved_bytes"].(float64)) != 0 {
		t.Fatalf("M3: expected 0 reserved after expiry reclaim, got %v", q2["reserved_bytes"])
	}
	if _, err := os.Stat(tokFile); !os.IsNotExist(err) {
		t.Fatalf("M3: sidecar file should be deleted after expiry reclaim")
	}

	// M2: API token list & revoke
	at := postJSON(t, ts.URL+"/api/v1/api-tokens", tok, map[string]any{"name": "test-tok", "expire_days": 7})
	atID := at["id"].(string)
	atSecret := at["token"].(string)
	if code := getStatus(t, ts.URL+"/api/v1/me", atSecret); code != 200 {
		t.Fatalf("M2: new api token want 200 got %d", code)
	}
	postJSON(t, ts.URL+"/api/v1/api-tokens/"+atID+"/revoke", tok, map[string]any{})
	if code := getStatus(t, ts.URL+"/api/v1/me", atSecret); code != 401 {
		t.Fatalf("M2: revoked api token want 401 got %d", code)
	}

	// M2: Password change revokes old JWT
	code, _, _ := doJSON(t, http.MethodPatch, ts.URL+"/api/v1/me", tok, map[string]any{
		"current_password": cfg.AdminPassword, "new_password": "NewAdminPass456!",
	})
	if code != 200 {
		t.Fatalf("M2: password change want 200 got %d", code)
	}
	if code := getStatus(t, ts.URL+"/api/v1/me", tok); code != 401 {
		t.Fatalf("M2: old JWT after password change want 401 got %d", code)
	}

	// Login with new password, then logout revokes session
	tok2 := postJSON(t, ts.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": "NewAdminPass456!"})["token"].(string)
	postJSON(t, ts.URL+"/api/v1/auth/logout", tok2, map[string]any{})
	if code := getStatus(t, ts.URL+"/api/v1/me", tok2); code != 401 {
		t.Fatalf("M2: logged-out JWT want 401 got %d", code)
	}

	// M5: Login rate limit triggers 429 after repeated failures
	hit429 := false
	for i := 0; i < 15; i++ {
		c := postRaw(t, ts.URL+"/api/v1/auth/login", map[string]any{"email": cfg.AdminEmail, "password": "wrong"})
		if c == 429 {
			hit429 = true
			break
		}
	}
	if !hit429 {
		t.Fatal("M5: expected 429 rate limit on repeated failed logins")
	}
}

func TestRegisterRejectsExistingEmail(t *testing.T) {
	_, ts, cfg := newTestApp(t, func(c *config.Config) {
		c.AllowOpenRegister = true
	})
	code := postRaw(t, ts.URL+"/api/v1/auth/register", map[string]any{
		"email": cfg.AdminEmail, "password": "AnotherPass123!", "display_name": "dup",
	})
	if code != 409 {
		t.Fatalf("register existing email want 409 got %d", code)
	}
	fresh := postJSON(t, ts.URL+"/api/v1/auth/register", "", map[string]any{
		"email": "brand-new@fasteda.local", "password": "AnotherPass123!", "display_name": "new",
	})
	if fresh["user_id"] == nil {
		t.Fatal("new email should still register")
	}
	again := postRaw(t, ts.URL+"/api/v1/auth/register", map[string]any{
		"email": "Brand-New@fasteda.local", "password": "AnotherPass123!", "display_name": "dup2",
	})
	if again != 409 {
		t.Fatalf("register same email different case want 409 got %d", again)
	}
}
