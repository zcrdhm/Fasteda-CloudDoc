package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fasteda/drive/internal/brand"
	"github.com/fasteda/drive/internal/syncclient"
)

//go:embed panel.html
var panelHTML string

var panelLogoPNG = brand.PNG(128, true)

// panelGuard protects the localhost control API against DNS-rebinding and cross-site requests:
// the Host header must be loopback, and every state-changing call must carry a custom header
// (browsers cannot send it cross-origin without a CORS preflight, which we never grant).
func panelGuard(serverURL func() string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" && host != "[::1]" && host != "::1" {
			writePanelJSON(w, 403, map[string]string{"error": "forbidden host"})
			return
		}
		if o := r.Header.Get("Origin"); o != "" && originAllowed(o, serverURL()) {
			w.Header().Set("Access-Control-Allow-Origin", o)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Fasteda")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Fasteda") != "1" {
			writePanelJSON(w, 403, map[string]string{"error": "missing X-Fasteda header"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// originAllowed lets the drive web UI (this machine, or the server the client is logged into)
// call the local panel. Other websites cannot.
func originAllowed(origin, serverURL string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	s, err := url.Parse(serverURL)
	if err != nil || s.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, s.Host) && strings.EqualFold(u.Scheme, s.Scheme)
}

type loginReq struct {
	ServerURL   string `json:"server_url"`
	Email       string `json:"email"`
	Password    string `json:"password"`
	TenantID    string `json:"tenant_id"`
	LocalDir    string `json:"local_dir"`
	WorkspaceID string `json:"workspace_id"`
}

type loginResult struct {
	Workspaces []syncclient.Workspace `json:"workspaces"`
	Backup     string                 `json:"backup_dir,omitempty"`
}

// performLogin authenticates, mints a device token, and (re)configures the engine. A switch of
// server/account/workspace resets sync state and protects the old folder content (see ApplyIdentity).
func performLogin(eng *syncclient.Engine, req loginReq) (*loginResult, error) {
	req.ServerURL = strings.TrimRight(strings.TrimSpace(req.ServerURL), "/")
	if req.ServerURL == "" {
		return nil, errors.New("请输入服务器地址")
	}
	req.Email = strings.TrimSpace(req.Email)
	cfg0 := eng.Config()
	cli := syncclient.NewClient(req.ServerURL, "")
	_ = cli.SetProxy(cfg0.Proxy)
	tok, me, err := cli.LoginTenant(req.Email, req.Password, strings.TrimSpace(req.TenantID), "")
	if err != nil {
		return nil, err
	}
	return applyAccount(eng, req.ServerURL, tok, me, req.Email, req.LocalDir, req.WorkspaceID)
}

// applyAccount (re)configures the engine for an authenticated device token — shared by password login
// and one-time pairing. A switch of server/account/workspace resets sync state and protects the old folder.
func applyAccount(eng *syncclient.Engine, serverURL, tok string, me *syncclient.MeResponse, fallbackEmail, reqLocalDir, reqWorkspaceID string) (*loginResult, error) {
	cfg0 := eng.Config()
	if len(me.Workspaces) == 0 {
		return nil, errors.New("该账号没有可同步的空间")
	}
	ws := me.Workspaces[0]
	if reqWorkspaceID != "" {
		for _, w := range me.Workspaces {
			if w.ID == reqWorkspaceID {
				ws = w
			}
		}
	}
	email := me.EmailOr(fallbackEmail)
	localDir := strings.TrimSpace(reqLocalDir)
	if localDir == "" {
		localDir = cfg0.LocalDir
	}
	changed := cfg0.WorkspaceID != "" && (cfg0.ServerURL != serverURL || !strings.EqualFold(cfg0.UserEmail, email) || cfg0.WorkspaceID != ws.ID)
	_ = os.MkdirAll(localDir, 0o755)
	backup, err := eng.ApplyIdentity(func(c *syncclient.Config) {
		if changed {
			c.ExcludedPaths = nil
		}
		c.ServerURL = serverURL
		c.Token = tok
		c.TokenStorage = ""
		c.UserEmail = email
		c.WorkspaceID, c.WorkspaceName, c.RootID = ws.ID, ws.Name, ws.RootID
		c.LocalDir = localDir
		c.Paused = false
	}, changed)
	if err != nil {
		return nil, err
	}
	_ = os.MkdirAll(localDir, 0o755)
	return &loginResult{Workspaces: me.Workspaces, Backup: backup}, nil
}

func (a *TrayApp) resolveRel(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("path required")
	}
	if filepath.IsAbs(p) {
		return a.Engine.RelFromLocal(p)
	}
	return p, nil
}

// bulk hydrates (pin) or frees a file or a whole folder.
func (a *TrayApp) bulk(p string, hydrate bool) (int, error) {
	cfg := a.Engine.Config()
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cfg.LocalDir, filepath.FromSlash(strings.TrimSuffix(p, syncclient.PlaceholderSuffix)))
	}
	st, err := os.Stat(abs)
	if err != nil && hydrate {
		st, err = os.Stat(abs + syncclient.PlaceholderSuffix) // real file absent, stub present
	}
	if err == nil && st.IsDir() {
		n := 0
		var firstErr error
		_ = filepath.WalkDir(abs, func(q string, d os.DirEntry, werr error) error {
			if werr != nil || d.IsDir() {
				return nil
			}
			if hydrate != syncclient.IsPlaceholderPath(q) {
				return nil
			}
			rel, e := a.Engine.RelFromLocal(q)
			if e != nil {
				return nil
			}
			if hydrate {
				_, e = a.Engine.Hydrate(rel)
			} else {
				e = a.Engine.Free(rel)
			}
			if e != nil {
				if firstErr == nil {
					firstErr = e
				}
			} else {
				n++
			}
			return nil
		})
		return n, firstErr
	}
	rel, err := a.resolveRel(p)
	if err != nil {
		return 0, err
	}
	if hydrate {
		_, err = a.Engine.Hydrate(rel)
	} else {
		err = a.Engine.Free(rel)
	}
	if err != nil {
		return 0, err
	}
	return 1, nil
}

func (a *TrayApp) startPanelServer(ln net.Listener) *http.Server {
	mux := http.NewServeMux()
	post := func(fn func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				writePanelJSON(w, 405, map[string]string{"error": "method not allowed"})
				return
			}
			fn(w, r)
		}
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(panelHTML))
	})
	mux.HandleFunc("/logo.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(panelLogoPNG)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		writePanelJSON(w, 200, a.Engine.Snapshot())
	})
	mux.HandleFunc("/api/sync", post(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("wait") == "1" {
			err := a.Engine.SyncOnce()
			resp := map[string]any{"ok": err == nil, "status": a.Engine.Snapshot()}
			if err != nil {
				resp["error"] = err.Error()
			}
			writePanelJSON(w, 200, resp)
			return
		}
		a.TriggerSync()
		writePanelJSON(w, 200, map[string]any{"ok": true})
	}))
	mux.HandleFunc("/api/pause", post(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Paused *bool `json:"paused"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Paused != nil {
			_ = a.Engine.UpdateConfig(func(c *syncclient.Config) { c.Paused = *req.Paused })
			if !*req.Paused {
				a.Engine.TriggerSync()
			}
		} else {
			a.TogglePause()
		}
		writePanelJSON(w, 200, a.Engine.Snapshot())
	}))
	mux.HandleFunc("/api/login", post(func(w http.ResponseWriter, r *http.Request) {
		var req loginReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePanelJSON(w, 400, map[string]string{"error": "invalid json"})
			return
		}
		res, err := performLogin(a.Engine, req)
		if err != nil {
			var tr *syncclient.TenantRequiredError
			if errors.As(err, &tr) {
				writePanelJSON(w, 409, map[string]any{"code": "tenant_required", "error": err.Error(), "tenants": tr.Tenants})
				return
			}
			writePanelJSON(w, 401, map[string]string{"error": err.Error()})
			return
		}
		a.TriggerSync()
		writePanelJSON(w, 200, map[string]any{"ok": true, "workspaces": res.Workspaces, "backup_dir": res.Backup, "status": a.Engine.Snapshot()})
	}))
	mux.HandleFunc("/api/logout", post(func(w http.ResponseWriter, r *http.Request) {
		cfg := a.Engine.Config()
		syncclient.ClearToken(&cfg)
		_ = a.Engine.UpdateConfig(func(c *syncclient.Config) { c.Token, c.TokenStorage = "", "" })
		writePanelJSON(w, 200, a.Engine.Snapshot())
	}))
	mux.HandleFunc("/api/workspaces", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.Engine.Config()
		if cfg.Token == "" || cfg.ServerURL == "" {
			writePanelJSON(w, 200, map[string]any{"workspaces": []any{}})
			return
		}
		me, err := a.Engine.Client().Me()
		if err != nil {
			writePanelJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writePanelJSON(w, 200, map[string]any{"workspaces": me.Workspaces})
	})
	mux.HandleFunc("/api/config", post(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			WorkspaceID   string `json:"workspace_id"`
			WorkspaceName string `json:"workspace_name"`
			RootID        string `json:"root_id"`
			LocalDir      string `json:"local_dir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePanelJSON(w, 400, map[string]string{"error": "invalid json"})
			return
		}
		cur := a.Engine.Config()
		changed := req.WorkspaceID != "" && req.RootID != "" && req.WorkspaceID != cur.WorkspaceID
		newDir := strings.TrimSpace(req.LocalDir)
		if newDir != "" {
			_ = os.MkdirAll(newDir, 0o755)
		}
		backup, err := a.Engine.ApplyIdentity(func(c *syncclient.Config) {
			if changed {
				c.WorkspaceID, c.WorkspaceName, c.RootID = req.WorkspaceID, req.WorkspaceName, req.RootID
				c.ExcludedPaths = nil
			}
			if newDir != "" {
				c.LocalDir = newDir
			}
		}, changed || (newDir != "" && newDir != cur.LocalDir))
		if err != nil {
			writePanelJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		a.TriggerSync()
		writePanelJSON(w, 200, map[string]any{"status": a.Engine.Snapshot(), "backup_dir": backup})
	}))
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			c := a.Engine.Config()
			writePanelJSON(w, 200, map[string]any{
				"interval_sec": c.IntervalSec, "notify": c.Notify, "on_demand": c.OnDemand, "on_demand_min_mb": c.OnDemandMinMB,
				"upload_kbps": c.UploadKBps, "download_kbps": c.DownloadKBps, "proxy": c.Proxy, "ignore_patterns": c.IgnorePatterns,
				"excluded_paths": c.ExcludedPaths, "token_storage": c.TokenStorage,
			})
			return
		}
		if r.Method != http.MethodPost {
			writePanelJSON(w, 405, map[string]string{"error": "method not allowed"})
			return
		}
		var req struct {
			IntervalSec    *int      `json:"interval_sec"`
			Notify         *bool     `json:"notify"`
			OnDemand       *bool     `json:"on_demand"`
			OnDemandMinMB  *int      `json:"on_demand_min_mb"`
			UploadKBps     *int      `json:"upload_kbps"`
			DownloadKBps   *int      `json:"download_kbps"`
			Proxy          *string   `json:"proxy"`
			IgnorePatterns *[]string `json:"ignore_patterns"`
			ExcludedPaths  *[]string `json:"excluded_paths"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePanelJSON(w, 400, map[string]string{"error": "invalid json"})
			return
		}
		if req.Proxy != nil && strings.TrimSpace(*req.Proxy) != "" {
			if err := syncclient.NewClient("http://x", "").SetProxy(*req.Proxy); err != nil {
				writePanelJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
		}
		_ = a.Engine.UpdateConfig(func(c *syncclient.Config) {
			if req.IntervalSec != nil && *req.IntervalSec >= 5 {
				c.IntervalSec = *req.IntervalSec
			}
			if req.Notify != nil {
				c.Notify = *req.Notify
			}
			if req.OnDemand != nil {
				c.OnDemand = *req.OnDemand
			}
			if req.OnDemandMinMB != nil && *req.OnDemandMinMB >= 0 {
				c.OnDemandMinMB = *req.OnDemandMinMB
			}
			if req.UploadKBps != nil && *req.UploadKBps >= 0 {
				c.UploadKBps = *req.UploadKBps
			}
			if req.DownloadKBps != nil && *req.DownloadKBps >= 0 {
				c.DownloadKBps = *req.DownloadKBps
			}
			if req.Proxy != nil {
				c.Proxy = strings.TrimSpace(*req.Proxy)
			}
			if req.IgnorePatterns != nil {
				c.IgnorePatterns = cleanList(*req.IgnorePatterns)
			}
			if req.ExcludedPaths != nil {
				c.ExcludedPaths = cleanList(*req.ExcludedPaths)
			}
		})
		a.TriggerSync()
		writePanelJSON(w, 200, map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/remote-tree", func(w http.ResponseWriter, r *http.Request) {
		cfg := a.Engine.Config()
		if cfg.Token == "" || cfg.RootID == "" {
			writePanelJSON(w, 200, map[string]any{"folders": []any{}})
			return
		}
		parent := r.URL.Query().Get("parent")
		prefix := strings.Trim(r.URL.Query().Get("path"), "/")
		if parent == "" {
			parent, prefix = cfg.RootID, ""
		}
		items, err := a.Engine.Client().ListChildren(parent)
		if err != nil {
			writePanelJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		type folder struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Path string `json:"path"`
		}
		out := []folder{}
		for _, it := range items {
			if it.Type != "folder" {
				continue
			}
			p := it.Name
			if prefix != "" {
				p = prefix + "/" + it.Name
			}
			out = append(out, folder{ID: it.ID, Name: it.Name, Path: p})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
		writePanelJSON(w, 200, map[string]any{"folders": out, "excluded": cfg.ExcludedPaths})
	})
	mux.HandleFunc("/api/placeholders", func(w http.ResponseWriter, r *http.Request) {
		m := a.Engine.ListPlaceholders()
		type item struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
		}
		out := make([]item, 0, len(m))
		for p, s := range m {
			out = append(out, item{p, s})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
		writePanelJSON(w, 200, map[string]any{"items": out})
	})
	pinFree := func(hydrate bool) http.HandlerFunc {
		return post(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Path string `json:"path"`
				Open bool   `json:"open"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writePanelJSON(w, 400, map[string]string{"error": "invalid json"})
				return
			}
			n, err := a.bulk(req.Path, hydrate)
			if err != nil {
				writePanelJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			real := ""
			if hydrate {
				if rel, e := a.resolveRel(req.Path); e == nil {
					real = filepath.Join(a.Engine.Config().LocalDir, filepath.FromSlash(rel))
				}
				if req.Open && real != "" {
					app, oerr := syncclient.OpenInLocalEditor(real)
					if oerr != nil {
						writePanelJSON(w, 500, map[string]string{"error": oerr.Error()})
						return
					}
					a.TriggerSync()
					writePanelJSON(w, 200, map[string]any{"ok": true, "count": n, "path": real, "app": app})
					return
				}
			}
			a.TriggerSync()
			writePanelJSON(w, 200, map[string]any{"ok": true, "count": n, "path": real})
		})
	}
	mux.HandleFunc("/api/hydrate", pinFree(true))
	mux.HandleFunc("/api/free", pinFree(false))
	// 打开文件：不下载，直接在网页端编辑器（或预览）中打开；禁止下载的文件同样可以这样打开。
	mux.HandleFunc("/api/open", post(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Path string `json:"path"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePanelJSON(w, 400, map[string]string{"error": "invalid json"})
			return
		}
		rel, err := a.resolveRel(req.Path)
		if err != nil {
			writePanelJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		u, err := a.Engine.OpenOnline(rel)
		if err != nil {
			writePanelJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		if err := syncclient.OpenPath(u); err != nil {
			writePanelJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writePanelJSON(w, 200, map[string]any{"ok": true, "url": u})
	}))
	// 网页「本地打开」：按 node 下载（已在同步目录中的直接用本地副本）并用 WPS / Office 打开。
	mux.HandleFunc("/api/open-node", post(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			NodeID string `json:"node_id"`
			Name   string `json:"name"`
			Path   string `json:"path"`
			Server string `json:"server"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePanelJSON(w, 400, map[string]string{"error": "invalid json"})
			return
		}
		cfg := a.Engine.Config()
		page := strings.TrimRight(strings.TrimSpace(req.Server), "/")
		logged := strings.TrimRight(cfg.ServerURL, "/")
		if page != "" && logged != "" && !strings.EqualFold(page, logged) {
			writePanelJSON(w, 409, map[string]string{"error": "同步客户端登录的服务器与当前网页不一致，请在客户端重新登录"})
			return
		}
		app, err := a.Engine.OpenLocalByNode(req.NodeID, req.Name, req.Path)
		if err != nil {
			code := 500
			if errors.Is(err, syncclient.ErrWebOnly) {
				code = 403
			}
			writePanelJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		writePanelJSON(w, 200, map[string]any{"ok": true, "app": app})
	}))
	mux.HandleFunc("/api/open-dir", post(func(w http.ResponseWriter, r *http.Request) {
		a.OpenLocalDir()
		writePanelJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/api/open-web", post(func(w http.ResponseWriter, r *http.Request) {
		a.OpenWebDrive()
		writePanelJSON(w, 200, map[string]bool{"ok": true})
	}))

	a.registerGeneralRoutes(mux, post)

	srv := &http.Server{Handler: panelGuard(func() string { return a.Engine.Config().ServerURL }, mux)}
	go func() { _ = srv.Serve(ln) }()
	return srv
}

func cleanList(in []string) []string {
	out := []string{}
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func writePanelJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
