package server_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/fasteda/drive/internal/config"
	"github.com/fasteda/drive/internal/server"
)

func TestMVPFlow(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.DataDir = dir
	cfg.DatabaseURL = "sqlite://" + filepath.Join(dir, "t.db")
	cfg.Listen = "127.0.0.1:0"
	cfg.PublicURL = "http://test"
	cfg.AdminEmail = "admin@test.local"
	cfg.AdminPassword = "Admin123!"
	cfg.JWTSecret = "test-non-default-jwt-secret-0123456789"
	cfg.MockDirectoryEnable = true
	cfg.MockDirectoryPassword = "AdPass123!"
	cfg.Office.Provider = "builtin"
	cfg.Office.DSURL = ""

	app, err := server.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	if err := app.Doctor(); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(app.Handler())
	defer ts.Close()

	// login admin
	tok := postJSON(t, ts.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})["token"].(string)
	me := getJSON(t, ts.URL+"/api/v1/me", tok)
	root := me["workspaces"].([]any)[0].(map[string]any)["root_id"].(string)

	// mkdir
	folder := postJSON(t, ts.URL+"/api/v1/nodes/"+root+"/mkdir", tok, map[string]any{"name": "docs"})["id"].(string)

	// upload
	content := []byte("hello fasteda drive office content v1")
	hash := sha256Hex(content)
	up := postJSON(t, ts.URL+"/api/v1/nodes/"+folder+"/uploads", tok, map[string]any{
		"filename": "readme.txt", "size": len(content), "content_hash": hash,
	})
	uploadID := up["upload_id"].(string)
	uploadURL := up["upload_url"].(string)
	// fix host to test server
	uploadURL = ts.URL + "/api/v1/uploads/" + uploadID + "/blob?token=" + up["upload_token"].(string)
	req, _ := http.NewRequest(http.MethodPut, uploadURL, bytes.NewReader(content))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("put blob %v %v", err, resp)
	}
	resp.Body.Close()
	file := postJSON(t, ts.URL+"/api/v1/uploads/"+uploadID+"/complete", tok, map[string]any{})
	fileID := file["id"].(string)

	// ACL: create second user in same tenant via invite needs same tenant - register creates new tenant.
	// Grant view to self is enough; create share instead.

	// share no download
	falseVal := false
	share := postJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/shares", tok, map[string]any{
		"permission": "view", "allow_download": false, "expire_hours": 24,
	})
	_ = falseVal
	stoken := share["token"].(string)
	opened := postJSON(t, ts.URL+"/api/v1/shares/"+stoken+"/open", "", map[string]any{})
	shareTok := opened["token"].(string)
	if opened["allow_download"].(bool) {
		t.Fatal("share should disallow download")
	}
	code := getStatus(t, ts.URL+"/api/v1/nodes/"+fileID+"/download", shareTok)
	if code != 403 {
		t.Fatalf("expected 403 download, got %d", code)
	}

	// office session for text
	sess := postJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/office/session", tok, map[string]any{})
	if sess["editor_mode"] != "builtin_text" {
		t.Fatalf("want builtin_text got %v", sess["editor_mode"])
	}
	v2 := []byte("hello fasteda drive office content v2 saved")
	cb := postJSON(t, ts.URL+"/api/v1/office/callback", "", map[string]any{
		"session_id": sess["session_id"], "version_key": sess["version_key"], "node_id": fileID,
		"status": 2, "content_base64": string(v2),
	})
	if cb["error"].(float64) != 0 {
		t.Fatalf("callback %v", cb)
	}
	// download must be signed relative url
	dl := getJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/download", tok)
	url, _ := dl["url"].(string)
	if url == "" || url[0] != '/' {
		t.Fatalf("download url should be relative signed path, got %v", dl["url"])
	}
	prev := getJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/preview", tok)
	if prev["kind"] != "text" {
		t.Fatalf("preview kind %v", prev["kind"])
	}
	// stale callback rejected
	stale := postRaw(t, ts.URL+"/api/v1/office/callback", map[string]any{
		"session_id": sess["session_id"], "version_key": sess["version_key"], "node_id": fileID,
		"status": 2, "content_base64": "stale",
	}, "")
	if stale != 409 {
		t.Fatalf("stale want 409 got %d", stale)
	}

	revs := getJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/revisions", tok)["items"].([]any)
	if len(revs) < 2 {
		t.Fatalf("want >=2 revisions, got %d", len(revs))
	}
	old := revs[len(revs)-1].(map[string]any)["id"].(string)
	postJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/revisions/"+old+"/restore", tok, map[string]any{})

	// directory bind + login
	conns := getJSON(t, ts.URL+"/api/v1/directory-connectors", tok)["items"].([]any)
	if len(conns) < 1 {
		t.Fatal("no connectors")
	}
	connID := conns[0].(map[string]any)["id"].(string)
	postJSON(t, ts.URL+"/api/v1/directory/bind", tok, map[string]any{
		"connector_id": connID, "username": "ad.user", "password": "AdPass123!",
	})
	dlogin := postJSON(t, ts.URL+"/api/v1/auth/login/directory", "", map[string]any{
		"connector_id": connID, "username": "ad.user", "password": "AdPass123!",
	})
	if dlogin["token"] == nil {
		t.Fatal("directory login failed")
	}

	// dedupe without proof fails path: challenge then wrong proof
	chal := postJSON(t, ts.URL+"/api/v1/nodes/"+folder+"/dedupe/challenge", tok, map[string]any{
		"content_hash": hash, "size": len(content),
	})
	if !chal["exists"].(bool) {
		t.Fatal("blob should exist")
	}
	code = postRaw(t, ts.URL+"/api/v1/nodes/"+folder+"/dedupe/verify", map[string]any{
		"challenge_id": chal["challenge_id"], "content_hash": hash, "filename": "dup.txt", "size": len(content),
		"proofs": []string{"deadbeef", "deadbeef", "deadbeef"},
	}, tok)
	if code != 403 {
		t.Fatalf("bad proof want 403 got %d", code)
	}

	// api token
	at := postJSON(t, ts.URL+"/api/v1/api-tokens", tok, map[string]any{"name": "ci"})
	_ = getJSON(t, ts.URL+"/api/v1/me", at["token"].(string))

	// audit
	aud := getJSON(t, ts.URL+"/api/v1/audit", tok)["items"].([]any)
	if len(aud) < 3 {
		t.Fatalf("audit too short %d", len(aud))
	}

	// trash still counts quota conceptually — just trash
	postJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/trash", tok, map[string]any{})
	postJSON(t, ts.URL+"/api/v1/nodes/"+fileID+"/restore", tok, map[string]any{})

}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func postJSON(t *testing.T, url, token string, body map[string]any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		t.Fatalf("POST %s -> %d %s", url, resp.StatusCode, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func postRaw(t *testing.T, url string, body map[string]any, token ...string) int {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if len(token) > 0 && token[0] != "" {
		req.Header.Set("Authorization", "Bearer "+token[0])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func getJSON(t *testing.T, url, token string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		t.Fatalf("GET %s -> %d %s", url, resp.StatusCode, raw)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func getStatus(t *testing.T, url, token string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}
