package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/fasteda/drive/internal/clientver"
	"github.com/fasteda/drive/internal/syncclient"
)

const trayVersion = clientver.Version

type TrayApp struct {
	Engine    *syncclient.Engine
	PanelAddr string
	panelSrv  *http.Server
}

func (a *TrayApp) TriggerSync() { a.Engine.TriggerSync() }

func (a *TrayApp) TogglePause() {
	_ = a.Engine.UpdateConfig(func(c *syncclient.Config) { c.Paused = !c.Paused })
	if !a.Engine.Config().Paused {
		a.Engine.TriggerSync()
	}
}

func (a *TrayApp) OpenLocalDir() {
	dir := a.Engine.Config().LocalDir
	_ = os.MkdirAll(dir, 0o755)
	_ = syncclient.OpenPath(dir)
}

func (a *TrayApp) OpenWebDrive() {
	u := a.Engine.Config().ServerURL
	if u == "" {
		u = "http://127.0.0.1:8080"
	}
	_ = syncclient.OpenPath(u)
}

func (a *TrayApp) OpenControlPanel() { _ = syncclient.OpenPath("http://" + a.PanelAddr) }

func (a *TrayApp) Shutdown() {
	a.Engine.Stop()
	if a.panelSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = a.panelSrv.Shutdown(ctx)
	}
}

func panelAddrDefault() string {
	if v := os.Getenv("FASTEDA_TRAY_ADDR"); v != "" {
		return v
	}
	return "127.0.0.1:18099"
}

func usage() {
	fmt.Print(`Fasteda Drive 同步客户端 ` + trayVersion + `

用法: fasteda-tray [命令]

  (无参数)               启动托盘 + 同步引擎 + 控制面板
  --headless             不显示托盘，仅运行同步引擎与控制面板
  login                  登录: --server URL --email E [--password P] [--tenant ID] [--dir DIR]
  pair                   用网页生成的配对码登录（免密码）: --server URL --code CODE | --file fasteda-pair.json | fasteda://…
  update                 从服务器下载并安装新版本
  logout                 退出登录并清除凭据
  status | sync | pause | resume
  open <路径>            在网页端编辑器中打开（不下载；禁止下载的文件同样可用）
  open-local <路径>      下载到本地并用 WPS / Office 打开（仅限允许下载的文件）
  pin <路径>             始终保留在本设备（下载占位文件/文件夹）
  free <路径>            释放本地空间（改为仅云端）
  install-autostart | uninstall-autostart   开机自启
  install-desktop        注册 .fasteda-cloud 双击打开与文件管理器右键脚本
  version
`)
}

func main() {
	if len(os.Args) > 1 {
		addr := panelAddrDefault()
		base := "http://" + addr
		switch os.Args[1] {
		case "version", "-v", "--version":
			fmt.Println("fasteda-tray", trayVersion)
			return
		case "help", "-h", "--help":
			usage()
			return
		case "status":
			callPanel("GET", base+"/api/status", nil)
			return
		case "sync":
			callPanel("POST", base+"/api/sync?wait=1", nil)
			return
		case "pause":
			callPanel("POST", base+"/api/pause", map[string]any{"paused": true})
			return
		case "resume":
			callPanel("POST", base+"/api/pause", map[string]any{"paused": false})
			return
		case "login":
			runCLILogin(os.Args[2:], base)
			return
		case "pair":
			runCLIPair(os.Args[2:], base)
			return
		case "handle-url":
			runHandleURL(os.Args[2:], base)
			return
		case "update":
			runCLIUpdate()
			return
		case "logout":
			runCLILogout(base)
			return
		case "open", "open-local", "pin", "free":
			runCLIPath(os.Args[1], os.Args[2:], base)
			return
		case "install-autostart":
			exitOnErr(installAutostart())
			fmt.Println("已设置开机自启:", selfExe())
			return
		case "uninstall-autostart":
			exitOnErr(uninstallAutostart())
			fmt.Println("已取消开机自启")
			return
		case "install-desktop":
			done, err := installDesktopIntegration()
			for _, d := range done {
				fmt.Println("✓", d)
			}
			exitOnErr(err)
			return
		}
	}

	fs := flag.NewFlagSet("fasteda-tray", flag.ExitOnError)
	headless := fs.Bool("headless", false, "run without tray icon (control panel + sync engine only)")
	panelAddr := fs.String("addr", panelAddrDefault(), "local control panel listen address")
	cfgPath := fs.String("config", syncclient.DefaultConfigPath(), "config file path")
	statePath := fs.String("state", syncclient.DefaultStatePath(), "sync state file path")
	_ = fs.Parse(os.Args[1:])

	// single-instance guard: the control panel port doubles as the lock
	ln, err := net.Listen("tcp", *panelAddr)
	for i := 0; err != nil && os.Getenv("FASTEDA_RESTARTED") == "1" && i < 30; i++ { // 重启：等旧实例释放端口
		time.Sleep(500 * time.Millisecond)
		ln, err = net.Listen("tcp", *panelAddr)
	}
	if err != nil {
		fmt.Println("Fasteda Drive 已在运行（", *panelAddr, "被占用）；打开控制面板")
		_ = syncclient.OpenPath("http://" + *panelAddr)
		return
	}

	cfg, err := syncclient.LoadConfig(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config failed: %v\n", err)
		os.Exit(1)
	}
	eng := syncclient.NewEngine(*cfgPath, *statePath, cfg)
	app := &TrayApp{Engine: eng, PanelAddr: *panelAddr}
	autoPairFromFile(eng) // 网页下载包内的 fasteda-pair.json：首次启动自动登录
	app.panelSrv = app.startPanelServer(ln)
	eng.Start()

	fmt.Printf("Fasteda Drive Tray v%s started\n", trayVersion)
	fmt.Printf("Control panel: http://%s\n", app.PanelAddr)
	fmt.Printf("Sync folder:   %s\n", cfg.LocalDir)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	if !*headless {
		go func() {
			<-sigCh
			app.Shutdown()
			quitNativeTray()
		}()
		if runNativeTray(app) {
			app.Shutdown()
			return
		}
		fmt.Println("托盘不可用，以无托盘模式运行（控制面板与同步引擎正常）")
	}
	<-sigCh
	app.Shutdown()
}

func exitOnErr(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}

func readPassword(prompt string) string {
	fmt.Fprint(os.Stderr, prompt)
	s, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return strings.TrimRight(s, "\r\n")
}

func runCLILogin(args []string, base string) {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:8080", "Fasteda server URL")
	email := fs.String("email", "", "user email")
	password := fs.String("password", "", "user password (omit to be prompted / use FASTEDA_PASSWORD)")
	tenantID := fs.String("tenant", "", "organisation (tenant) id when the account belongs to several")
	localDir := fs.String("dir", "", "local sync directory")
	cfgPath := fs.String("config", syncclient.DefaultConfigPath(), "config file path")
	statePath := fs.String("state", syncclient.DefaultStatePath(), "sync state file path")
	_ = fs.Parse(args)
	if *email == "" {
		fmt.Fprintln(os.Stderr, "usage: fasteda-tray login --server URL --email EMAIL [--password PASS] [--tenant ID] [--dir DIR]")
		os.Exit(2)
	}
	pw := *password
	if pw == "" {
		pw = os.Getenv("FASTEDA_PASSWORD")
	}
	if pw == "" {
		pw = readPassword("密码: ")
	}
	req := loginReq{ServerURL: *serverURL, Email: *email, Password: pw, TenantID: *tenantID, LocalDir: *localDir}

	// Prefer the running daemon so its in-memory engine picks the new account up immediately.
	b, _ := json.Marshal(req)
	if resp, err := panelRequest("POST", base+"/api/login", b); err == nil {
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out struct {
			OK      bool   `json:"ok"`
			Error   string `json:"error"`
			Code    string `json:"code"`
			Backup  string `json:"backup_dir"`
			Tenants []syncclient.Tenant
			Status  syncclient.StatusSnapshot `json:"status"`
		}
		_ = json.Unmarshal(raw, &out)
		switch {
		case resp.StatusCode == 409 && out.Code == "tenant_required":
			printTenants(out.Tenants)
			os.Exit(3)
		case !out.OK:
			fmt.Fprintln(os.Stderr, "login failed:", out.Error)
			os.Exit(1)
		}
		fmt.Printf("Logged in as %s -> workspace %q -> %s\n", out.Status.UserEmail, out.Status.WorkspaceName, out.Status.LocalDir)
		if out.Backup != "" {
			fmt.Println("原同步目录内容已备份到", out.Backup)
		}
		return
	}

	cfg, err := syncclient.LoadConfig(*cfgPath)
	exitOnErr(err)
	eng := syncclient.NewEngine(*cfgPath, *statePath, cfg)
	if req.LocalDir == "" {
		req.LocalDir = cfg.LocalDir
	}
	res, err := performLogin(eng, req)
	if err != nil {
		var tr *syncclient.TenantRequiredError
		if errors.As(err, &tr) {
			printTenants(tr.Tenants)
			os.Exit(3)
		}
		fmt.Fprintf(os.Stderr, "login failed: %v\n", err)
		os.Exit(1)
	}
	c := eng.Config()
	fmt.Printf("Logged in as %s -> workspace %q -> %s (凭据存储: %s)\n", c.UserEmail, c.WorkspaceName, c.LocalDir, map[bool]string{true: "系统钥匙串", false: "配置文件(0600)"}[c.TokenStorage == "keyring"])
	if res.Backup != "" {
		fmt.Println("原同步目录内容已备份到", res.Backup)
	}
}

func printTenants(ts []syncclient.Tenant) {
	fmt.Fprintln(os.Stderr, "该账号属于多个组织，请用 --tenant 指定其一:")
	for _, t := range ts {
		fmt.Fprintf(os.Stderr, "  --tenant %s    # %s\n", t.ID, t.Name)
	}
}

func runCLILogout(base string) {
	if resp, err := panelRequest("POST", base+"/api/logout", []byte("{}")); err == nil {
		resp.Body.Close()
		fmt.Println("已退出登录并清除凭据")
		return
	}
	cfgPath := syncclient.DefaultConfigPath()
	cfg, err := syncclient.LoadConfig(cfgPath)
	exitOnErr(err)
	syncclient.ClearToken(cfg)
	exitOnErr(syncclient.SaveConfig(cfgPath, cfg))
	fmt.Println("已退出登录并清除凭据")
}

// runCLIPath implements open/pin/free for files in the sync folder.
func runCLIPath(cmd string, args []string, base string) {
	if len(args) == 0 {
		fmt.Fprintf(os.Stderr, "usage: fasteda-tray %s <path>\n", cmd)
		os.Exit(2)
	}
	for _, p := range args {
		abs, err := filepath.Abs(p)
		exitOnErr(err)
		abs = strings.TrimSuffix(abs, syncclient.PlaceholderSuffix) // work on the real name either way
		body, _ := json.Marshal(map[string]any{"path": abs, "open": cmd == "open-local"})
		ep := "/api/hydrate"
		switch cmd {
		case "open":
			ep = "/api/open"
		case "free":
			ep = "/api/free"
		}
		if resp, err := panelRequest("POST", base+ep, body); err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var out struct {
				Error string `json:"error"`
				Count int    `json:"count"`
			}
			_ = json.Unmarshal(raw, &out)
			if resp.StatusCode >= 300 {
				fmt.Fprintf(os.Stderr, "%s: %s\n", p, out.Error)
				notifyErr(p, out.Error)
				os.Exit(1)
			}
			fmt.Printf("%s: ok (%d)\n", p, out.Count)
			continue
		}
		// daemon not running: operate directly on the sync state
		cfg, err := syncclient.LoadConfig(syncclient.DefaultConfigPath())
		exitOnErr(err)
		eng := syncclient.NewEngine(syncclient.DefaultConfigPath(), syncclient.DefaultStatePath(), cfg)
		rel, err := eng.RelFromLocal(abs)
		exitOnErr(err)
		switch cmd {
		case "free":
			exitOnErr(eng.Free(rel))
		case "open":
			u, err := eng.OpenOnline(rel)
			exitOnErr(err)
			exitOnErr(syncclient.OpenPath(u))
		default:
			real, err := eng.Hydrate(rel)
			exitOnErr(err)
			if cmd == "open-local" {
				_, err = syncclient.OpenInLocalEditor(real)
				exitOnErr(err)
			}
		}
		fmt.Printf("%s: ok\n", p)
	}
}

func notifyErr(p, msg string) {
	if bin, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command(bin, "-a", "Fasteda Drive", "无法处理 "+filepath.Base(p), msg).Start()
	}
}

func panelRequest(method, url string, body []byte) (*http.Response, error) {
	req, _ := http.NewRequest(method, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Fasteda", "1")
	c := &http.Client{Timeout: 10 * time.Minute}
	return c.Do(req)
}

func callPanel(method, url string, body any) {
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	resp, err := panelRequest(method, url, b)
	if err != nil {
		fmt.Fprintf(os.Stderr, "tray daemon not reachable: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var v any
	if json.Unmarshal(raw, &v) == nil {
		out, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(out))
		return
	}
	fmt.Println(string(raw))
}
