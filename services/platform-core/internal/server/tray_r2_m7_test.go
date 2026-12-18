package server_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fasteda/drive/internal/syncclient"
)

func TestR2CookieAuthAndM7ImageWatermark(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)

	// 1. R2: Login sets HttpOnly cookie and works without Authorization header
	loginBody := `{"email":"` + cfg.AdminEmail + `","password":"` + cfg.AdminPassword + `"}`
	resp, err := http.Post(srv.URL+"/api/v1/auth/login", "application/json", strings.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("login status=%d", resp.StatusCode)
	}
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "fasteda_session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || sessionCookie.Value == "" {
		t.Fatalf("expected HttpOnly fasteda_session cookie, got %+v", resp.Cookies())
	}

	// Access /api/v1/me using ONLY the HttpOnly cookie
	meReq, _ := http.NewRequest("GET", srv.URL+"/api/v1/me", nil)
	meReq.AddCookie(sessionCookie)
	meResp, err := http.DefaultClient.Do(meReq)
	if err != nil || meResp.StatusCode != 200 {
		t.Fatalf("cookie /me failed: err=%v status=%v", err, meResp)
	}
	var meData struct {
		Workspaces []struct {
			RootID string `json:"root_id"`
		} `json:"workspaces"`
	}
	_ = json.NewDecoder(meResp.Body).Decode(&meData)
	meResp.Body.Close()
	rootID := meData.Workspaces[0].RootID

	// 2. M7: Enable download watermark, upload PNG, verify watermarked PNG download
	wmReq, _ := http.NewRequest("PUT", srv.URL+"/api/v1/policies", strings.NewReader(`{"watermark_enabled":true,"watermark_text":"{{user}} TOP-SECRET","watermark_on_download":true}`))
	wmReq.Header.Set("Content-Type", "application/json")
	wmReq.AddCookie(sessionCookie)
	wmResp, err := http.DefaultClient.Do(wmReq)
	if err != nil || wmResp.StatusCode != 200 {
		t.Fatalf("enable watermark failed: err=%v resp=%v", err, wmResp)
	}
	wmResp.Body.Close()

	// Generate a 240x120 solid white PNG
	img := image.NewRGBA(image.Rect(0, 0, 240, 120))
	for y := 0; y < 120; y++ {
		for x := 0; x < 240; x++ {
			img.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	origBytes := pngBuf.Bytes()

	cli := syncclient.NewClient(srv.URL, sessionCookie.Value)
	nodeID, _, err := cli.UploadBytes(rootID, "diagram.png", origBytes, true)
	if err != nil {
		t.Fatalf("upload png failed: %v", err)
	}

	dlReq, _ := http.NewRequest("GET", srv.URL+"/api/v1/nodes/"+nodeID+"/download", nil)
	dlReq.AddCookie(sessionCookie)
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil || dlResp.StatusCode != 200 {
		t.Fatalf("download url failed: err=%v", err)
	}
	var dlInfo struct {
		URL string `json:"url"`
	}
	_ = json.NewDecoder(dlResp.Body).Decode(&dlInfo)
	dlResp.Body.Close()

	blobURL := dlInfo.URL
	if strings.HasPrefix(blobURL, "http://test") {
		blobURL = srv.URL + strings.TrimPrefix(blobURL, "http://test")
	} else if strings.HasPrefix(blobURL, "/") {
		blobURL = srv.URL + blobURL
	}
	blobResp, err := http.Get(blobURL)
	if err != nil {
		t.Fatal(err)
	}
	defer blobResp.Body.Close()
	if blobResp.Header.Get("X-Fasteda-Watermarked") != "1" {
		t.Fatalf("expected X-Fasteda-Watermarked: 1, got %q", blobResp.Header.Get("X-Fasteda-Watermarked"))
	}
	outBytes, _ := io.ReadAll(blobResp.Body)
	if bytes.Equal(outBytes, origBytes) {
		t.Fatalf("watermarked PNG should differ from original")
	}
	decoded, err := png.Decode(bytes.NewReader(outBytes))
	if err != nil || decoded.Bounds().Dx() != 240 || decoded.Bounds().Dy() != 120 {
		t.Fatalf("watermarked output is not a valid 240x120 PNG: err=%v", err)
	}

	// 3. R2: Logout revokes session & clears cookie
	loReq, _ := http.NewRequest("POST", srv.URL+"/api/v1/auth/logout", nil)
	loReq.AddCookie(sessionCookie)
	loResp, err := http.DefaultClient.Do(loReq)
	if err != nil || loResp.StatusCode != 200 {
		t.Fatalf("logout failed: err=%v", err)
	}
	loResp.Body.Close()

	meReq2, _ := http.NewRequest("GET", srv.URL+"/api/v1/me", nil)
	meReq2.AddCookie(sessionCookie)
	meResp2, _ := http.DefaultClient.Do(meReq2)
	if meResp2.StatusCode != 401 {
		t.Fatalf("expected 401 after cookie logout, got %d", meResp2.StatusCode)
	}
	meResp2.Body.Close()
}

func TestTrayBidirectionalSyncAndConflicts(t *testing.T) {
	_, srv, appCfg := newTestApp(t, nil)

	cli := syncclient.NewClient(srv.URL, "")
	tok, me, err := cli.Login(appCfg.AdminEmail, appCfg.AdminPassword, "test-tray")
	if err != nil {
		t.Fatalf("tray login failed: %v", err)
	}
	ws := me.Workspaces[0]
	tmp := t.TempDir()
	localDir := filepath.Join(tmp, "FastedaDrive")
	cfgPath := filepath.Join(tmp, "config.json")
	statePath := filepath.Join(tmp, "state.json")

	cfg := &syncclient.Config{
		ServerURL:     srv.URL,
		Token:         tok,
		UserEmail:     me.User.Email,
		WorkspaceID:   ws.ID,
		WorkspaceName: ws.Name,
		RootID:        ws.RootID,
		LocalDir:      localDir,
		IntervalSec:   15,
		Notify:        false,
	}
	eng := syncclient.NewEngine(cfgPath, statePath, cfg)

	// Step 1: Create local nested file + remote file, run SyncOnce -> both should sync!
	_ = os.MkdirAll(filepath.Join(localDir, "docs"), 0o755)
	_ = os.WriteFile(filepath.Join(localDir, "docs", "local.txt"), []byte("hello from local"), 0o644)
	if _, _, err := cli.UploadBytes(ws.RootID, "cloud.txt", []byte("hello from cloud"), true); err != nil {
		t.Fatalf("seed remote failed: %v", err)
	}
	if err := eng.SyncOnce(); err != nil {
		t.Fatalf("sync 1 failed: %v", err)
	}
	gotCloud, err := os.ReadFile(filepath.Join(localDir, "cloud.txt"))
	if err != nil || string(gotCloud) != "hello from cloud" {
		t.Fatalf("expected cloud.txt downloaded locally, got err=%v content=%q", err, string(gotCloud))
	}
	st := eng.Snapshot()
	if st.Uploaded < 1 || st.Downloaded < 1 || st.SyncedFiles != 2 {
		t.Fatalf("unexpected sync 1 stats: %+v", st)
	}

	// Step 2: Modify local file -> should overwrite remote as revision v2
	_ = os.WriteFile(filepath.Join(localDir, "docs", "local.txt"), []byte("local v2 content"), 0o644)
	if err := eng.SyncOnce(); err != nil {
		t.Fatalf("sync 2 failed: %v", err)
	}

	// Step 3: Simulate conflict (edit both local and remote cloud.txt)
	_ = os.WriteFile(filepath.Join(localDir, "cloud.txt"), []byte("local conflicting edit"), 0o644)
	if _, _, err := cli.UploadBytes(ws.RootID, "cloud.txt", []byte("remote conflicting edit"), true); err != nil {
		t.Fatalf("remote conflict upload failed: %v", err)
	}
	if err := eng.SyncOnce(); err != nil {
		t.Fatalf("sync 3 conflict failed: %v", err)
	}
	st3 := eng.Snapshot()
	if st3.Conflicts != 1 {
		t.Fatalf("expected 1 conflict, got %+v", st3)
	}
	// Original cloud.txt should now have remote version, and a conflict copy should exist
	gotOrig, _ := os.ReadFile(filepath.Join(localDir, "cloud.txt"))
	if string(gotOrig) != "remote conflicting edit" {
		t.Fatalf("expected remote version at cloud.txt, got %q", string(gotOrig))
	}
	// 本地版本以同名序号名保存（与网页端"自动重命名"一致）
	if b, err := os.ReadFile(filepath.Join(localDir, "cloud_1.txt")); err != nil || string(b) != "local conflicting edit" {
		t.Fatalf("expected local version kept as cloud_1.txt, got err=%v content=%q", err, string(b))
	}
	// 冲突副本已入云端；下一轮同步不应再产生冲突
	if err := eng.SyncOnce(); err != nil {
		t.Fatalf("sync 4 failed: %v", err)
	}
	if st4 := eng.Snapshot(); st4.Conflicts != st3.Conflicts {
		t.Fatalf("conflict should not repeat after renaming: %+v", st4)
	}
	req, _ := http.NewRequest("GET", srv.URL+"/api/v1/nodes/"+ws.RootID+"/children", nil)
	req.Header.Set("Authorization", "Bearer "+cli.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("list remote children: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), `"name":"cloud_1.txt"`) {
		t.Fatalf("cloud_1.txt should exist remotely, children: %s", body)
	}
}
