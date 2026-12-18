package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fasteda/drive/internal/clientver"
	"github.com/fasteda/drive/internal/syncclient"
)

// ---------------------------------------------------------------------------
// 网页 ↔ 客户端联动：一次性配对码（免输入账号密码）
// ---------------------------------------------------------------------------

const pairFileName = "fasteda-pair.json"

type pairInfo struct {
	Server string `json:"server"`
	Code   string `json:"code"`
}

// parsePairURL parses fasteda://pair?server=https%3A%2F%2Fdrive.corp&code=ABCD-EFGH-JKLM
func parsePairURL(raw string) (pairInfo, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "fasteda" {
		return pairInfo{}, errors.New("不是有效的 fasteda:// 链接")
	}
	q := u.Query()
	p := pairInfo{Server: q.Get("server"), Code: q.Get("code")}
	if p.Server == "" || p.Code == "" {
		return p, errors.New("链接缺少 server 或 code")
	}
	return p, nil
}

func readPairFile(path string) (pairInfo, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return pairInfo{}, err
	}
	var p pairInfo
	if err := json.Unmarshal(b, &p); err != nil {
		return p, err
	}
	if p.Server == "" || p.Code == "" {
		return p, errors.New("配对文件缺少 server 或 code")
	}
	return p, nil
}

func pairFileCandidates() []string {
	out := []string{filepath.Join(filepath.Dir(selfExe()), pairFileName), filepath.Join(syncclient.DefaultConfigDir(), pairFileName)}
	return out
}

// performPair redeems a pairing code and configures the engine — no password involved.
func performPair(eng *syncclient.Engine, server, code, localDir string) (*loginResult, error) {
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if server == "" || strings.TrimSpace(code) == "" {
		return nil, errors.New("请提供服务器地址和配对码")
	}
	cli := syncclient.NewClient(server, "")
	_ = cli.SetProxy(eng.Config().Proxy)
	tok, me, err := cli.RedeemPairing(strings.TrimSpace(code), "")
	if err != nil {
		return nil, err
	}
	return applyAccount(eng, server, tok, me, "", localDir, "")
}

// autoPairFromFile logs in automatically when a pairing file sits next to the executable (the
// "download from web" package) and the client is not logged in yet.
func autoPairFromFile(eng *syncclient.Engine) {
	if eng.Config().Token != "" {
		return
	}
	for _, f := range pairFileCandidates() {
		p, err := readPairFile(f)
		if err != nil {
			continue
		}
		if _, err := performPair(eng, p.Server, p.Code, ""); err != nil {
			fmt.Println("自动登录失败：", err)
			var ae *syncclient.APIError
			if errors.As(err, &ae) && ae.Status >= 400 && ae.Status < 500 { // 码已失效：不再重复尝试
				_ = os.Rename(f, f+".expired")
			}
			continue
		}
		_ = os.Remove(f)
		fmt.Println("已通过配对文件自动登录:", eng.Config().UserEmail)
		return
	}
}

func runCLIPair(args []string, base string) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	server := fs.String("server", "", "Fasteda server URL")
	code := fs.String("code", "", "pairing code from the web UI")
	file := fs.String("file", "", "pairing file (fasteda-pair.json)")
	dir := fs.String("dir", "", "local sync directory")
	_ = fs.Parse(args)
	p := pairInfo{Server: *server, Code: *code}
	if rest := fs.Args(); len(rest) > 0 && strings.HasPrefix(rest[0], "fasteda://") {
		u, err := parsePairURL(rest[0])
		exitOnErr(err)
		p = u
	}
	if *file != "" {
		f, err := readPairFile(*file)
		exitOnErr(err)
		p = f
	}
	if p.Server == "" || p.Code == "" {
		fmt.Fprintln(os.Stderr, "usage: fasteda-tray pair --server URL --code CODE   |   pair --file fasteda-pair.json   |   pair fasteda://pair?...")
		os.Exit(2)
	}
	doPair(p, *dir, base, false)
}

// doPair pairs through the running daemon when available, otherwise directly (optionally starting the daemon).
func doPair(p pairInfo, dir, base string, startDaemon bool) {
	body, _ := json.Marshal(map[string]string{"server_url": p.Server, "code": p.Code, "local_dir": dir})
	if resp, err := panelRequest("POST", base+"/api/pair", body); err == nil {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out struct {
			OK     bool   `json:"ok"`
			Error  string `json:"error"`
			Status struct {
				UserEmail     string `json:"user_email"`
				WorkspaceName string `json:"workspace_name"`
			} `json:"status"`
		}
		_ = json.Unmarshal(raw, &out)
		if !out.OK {
			fmt.Fprintln(os.Stderr, "配对失败:", out.Error)
			os.Exit(1)
		}
		fmt.Printf("已登录 %s → 空间「%s」\n", out.Status.UserEmail, out.Status.WorkspaceName)
		return
	}
	cfgPath := syncclient.DefaultConfigPath()
	cfg, err := syncclient.LoadConfig(cfgPath)
	exitOnErr(err)
	eng := syncclient.NewEngine(cfgPath, syncclient.DefaultStatePath(), cfg)
	if _, err := performPair(eng, p.Server, p.Code, dir); err != nil {
		fmt.Fprintln(os.Stderr, "配对失败:", err)
		os.Exit(1)
	}
	c := eng.Config()
	fmt.Printf("已登录 %s → 空间「%s」→ %s\n", c.UserEmail, c.WorkspaceName, c.LocalDir)
	if startDaemon {
		_ = exec.Command(selfExe()).Start()
	}
}

// runHandleURL is the fasteda:// URL-scheme entry point (registered by install-desktop).
func runHandleURL(args []string, base string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: fasteda-tray handle-url fasteda://pair?server=...&code=... | fasteda://open-local?...")
		os.Exit(2)
	}
	u, err := url.Parse(strings.TrimSpace(args[0]))
	if err != nil || u.Scheme != "fasteda" {
		notifyErr(args[0], "不是有效的 fasteda:// 链接")
		os.Exit(1)
	}
	switch strings.ToLower(u.Host) {
	case "open-local":
		runOpenLocalURL(u, base)
	default:
		p, err := parsePairURL(args[0])
		if err != nil {
			notifyErr(args[0], err.Error())
			exitOnErr(err)
		}
		doPair(p, "", base, true)
		_ = syncclient.OpenPath("http://" + panelAddrDefault())
	}
}

// runOpenLocalURL handles fasteda://open-local?server=&node=&name=&path=
func runOpenLocalURL(u *url.URL, base string) {
	q := u.Query()
	body, _ := json.Marshal(map[string]string{
		"node_id": q.Get("node"),
		"name":    q.Get("name"),
		"path":    q.Get("path"),
		"server":  q.Get("server"),
	})
	if resp, err := panelRequest("POST", base+"/api/open-node", body); err == nil {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
			App   string `json:"app"`
		}
		_ = json.Unmarshal(raw, &out)
		if !out.OK {
			msg := out.Error
			if msg == "" {
				msg = "无法用本地软件打开"
			}
			notifyErr(q.Get("name"), msg)
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(1)
		}
		fmt.Println("已用", out.App, "打开", q.Get("name"))
		return
	}
	cfg, err := syncclient.LoadConfig(syncclient.DefaultConfigPath())
	exitOnErr(err)
	page := strings.TrimRight(strings.TrimSpace(q.Get("server")), "/")
	logged := strings.TrimRight(cfg.ServerURL, "/")
	if page != "" && logged != "" && !strings.EqualFold(page, logged) {
		msg := "同步客户端登录的服务器与当前网页不一致，请在客户端重新登录"
		notifyErr(q.Get("name"), msg)
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
	eng := syncclient.NewEngine(syncclient.DefaultConfigPath(), syncclient.DefaultStatePath(), cfg)
	app, err := eng.OpenLocalByNode(q.Get("node"), q.Get("name"), q.Get("path"))
	if err != nil {
		notifyErr(q.Get("name"), err.Error())
		exitOnErr(err)
	}
	fmt.Println("已用", app, "打开", q.Get("name"))
}

// ---------------------------------------------------------------------------
// 自动更新：从服务器下载匹配平台的新版本并替换自身
// ---------------------------------------------------------------------------

func versionNewer(remote, local string) bool {
	parse := func(v string) []int {
		var out []int
		for _, s := range strings.Split(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".") {
			n, _ := strconv.Atoi(s)
			out = append(out, n)
		}
		return out
	}
	r, l := parse(remote), parse(local)
	for i := 0; i < 3; i++ {
		var a, b int
		if i < len(r) {
			a = r[i]
		}
		if i < len(l) {
			b = l[i]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

type updateInfo struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Newer     bool   `json:"newer"`
	Available bool   `json:"available"` // 服务器上有适合本平台的包
	URL       string `json:"url,omitempty"`
}

func checkUpdate(cfg syncclient.Config) (*updateInfo, error) {
	if cfg.ServerURL == "" {
		return nil, errors.New("尚未设置服务器地址")
	}
	cli := syncclient.NewClient(cfg.ServerURL, "")
	_ = cli.SetProxy(cfg.Proxy)
	li, err := cli.LatestClient()
	if err != nil {
		return nil, err
	}
	info := &updateInfo{Current: clientver.Version, Latest: li.Version, Newer: versionNewer(li.Version, clientver.Version)}
	for _, p := range li.Platforms {
		if p.OS == runtime.GOOS && p.Arch == runtime.GOARCH && p.Available {
			info.Available = true
			info.URL = strings.TrimRight(cfg.ServerURL, "/") + p.URL
		}
	}
	return info, nil
}

// selfUpdate downloads the new binary, smoke-tests it (`version`), and swaps it in. Takes effect on restart.
func selfUpdate(cfg syncclient.Config) (string, error) {
	info, err := checkUpdate(cfg)
	if err != nil {
		return "", err
	}
	if !info.Newer {
		return info.Latest, errors.New("已是最新版本")
	}
	if !info.Available {
		return info.Latest, errors.New("服务器上没有适合本平台的新版本")
	}
	exe := selfExe()
	tmp := exe + ".new"
	client := &http.Client{Timeout: 10 * time.Minute}
	resp, err := client.Get(info.URL)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", fmt.Errorf("无法写入 %s: %w", filepath.Dir(exe), err)
	}
	n, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil || n < 1<<20 {
		_ = os.Remove(tmp)
		return "", errors.New("下载的文件不完整")
	}
	out, err := exec.Command(tmp, "version").CombinedOutput()
	if err != nil || !strings.Contains(string(out), info.Latest) {
		_ = os.Remove(tmp)
		return "", errors.New("新版本自检未通过，已放弃更新")
	}
	if runtime.GOOS == "windows" { // 运行中的 exe 不能被覆盖，但可以改名
		_ = os.Remove(exe + ".old")
		if err := os.Rename(exe, exe+".old"); err != nil {
			return "", err
		}
	}
	if err := os.Rename(tmp, exe); err != nil {
		return "", err
	}
	return info.Latest, nil
}

// restartSelf starts a fresh instance (which waits for this one to release the control-panel port).
func restartSelf() error {
	cmd := exec.Command(selfExe(), os.Args[1:]...)
	cmd.Env = append(os.Environ(), "FASTEDA_RESTARTED=1")
	return cmd.Start()
}

func runCLIUpdate() {
	cfg, err := syncclient.LoadConfig(syncclient.DefaultConfigPath())
	exitOnErr(err)
	info, err := checkUpdate(*cfg)
	exitOnErr(err)
	fmt.Printf("当前 %s，服务器版本 %s\n", info.Current, info.Latest)
	if !info.Newer {
		fmt.Println("已是最新版本")
		return
	}
	v, err := selfUpdate(*cfg)
	exitOnErr(err)
	fmt.Println("已更新到", v, "，重新启动客户端后生效")
}

// ---------------------------------------------------------------------------
// 控制面板的「通用 / 关于」接口
// ---------------------------------------------------------------------------

func (a *TrayApp) registerGeneralRoutes(mux *http.ServeMux, post func(func(http.ResponseWriter, *http.Request)) http.HandlerFunc) {
	mux.HandleFunc("/api/about", func(w http.ResponseWriter, r *http.Request) {
		writePanelJSON(w, 200, map[string]any{
			"version": clientver.Version, "os": runtime.GOOS, "arch": runtime.GOARCH, "exe": selfExe(),
			"config_path": syncclient.DefaultConfigPath(), "autostart": autostartEnabled(),
			"url_scheme": urlSchemeRegistered(),
		})
	})
	mux.HandleFunc("/api/autostart", post(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Enabled bool `json:"enabled"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var err error
		if req.Enabled {
			err = installAutostart()
		} else {
			err = uninstallAutostart()
		}
		if err != nil {
			writePanelJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writePanelJSON(w, 200, map[string]any{"ok": true, "autostart": autostartEnabled()})
	}))
	mux.HandleFunc("/api/pair", post(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ServerURL string `json:"server_url"`
			Code      string `json:"code"`
			LocalDir  string `json:"local_dir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePanelJSON(w, 400, map[string]string{"error": "invalid json"})
			return
		}
		res, err := performPair(a.Engine, req.ServerURL, req.Code, req.LocalDir)
		if err != nil {
			writePanelJSON(w, 401, map[string]string{"error": err.Error()})
			return
		}
		a.TriggerSync()
		writePanelJSON(w, 200, map[string]any{"ok": true, "workspaces": res.Workspaces, "backup_dir": res.Backup, "status": a.Engine.Snapshot()})
	}))
	mux.HandleFunc("/api/update-check", func(w http.ResponseWriter, r *http.Request) {
		info, err := checkUpdate(a.Engine.Config())
		if err != nil {
			writePanelJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		writePanelJSON(w, 200, info)
	})
	mux.HandleFunc("/api/update", post(func(w http.ResponseWriter, r *http.Request) {
		v, err := selfUpdate(a.Engine.Config())
		if err != nil {
			writePanelJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writePanelJSON(w, 200, map[string]any{"ok": true, "version": v})
	}))
	mux.HandleFunc("/api/restart", post(func(w http.ResponseWriter, r *http.Request) {
		if err := restartSelf(); err != nil {
			writePanelJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		writePanelJSON(w, 200, map[string]bool{"ok": true})
		go func() {
			time.Sleep(300 * time.Millisecond)
			a.Shutdown()
			quitNativeTray()
			os.Exit(0)
		}()
	}))
	mux.HandleFunc("/api/open-config-dir", post(func(w http.ResponseWriter, r *http.Request) {
		_ = syncclient.OpenPath(syncclient.DefaultConfigDir())
		writePanelJSON(w, 200, map[string]bool{"ok": true})
	}))
	mux.HandleFunc("/api/desktop-integration", post(func(w http.ResponseWriter, r *http.Request) {
		done, err := installDesktopIntegration()
		if err != nil {
			writePanelJSON(w, 500, map[string]any{"error": err.Error(), "done": done})
			return
		}
		writePanelJSON(w, 200, map[string]any{"ok": true, "done": done})
	}))
}
