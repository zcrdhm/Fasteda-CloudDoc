package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/fasteda/drive/internal/brand"
)

func selfExe() string {
	p, err := os.Executable()
	if err != nil {
		return "fasteda-tray"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func xdgDataHome() string {
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return v
	}
	return filepath.Join(homeDir(), ".local", "share")
}

func xdgConfigHome() string {
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		return v
	}
	return filepath.Join(homeDir(), ".config")
}

// ---------------------------------------------------------------------------
// autostart
// ---------------------------------------------------------------------------

func installAutostart() error {
	exe := selfExe()
	switch runtime.GOOS {
	case "linux":
		dir := filepath.Join(xdgConfigHome(), "autostart")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		desktop := "[Desktop Entry]\nType=Application\nName=Fasteda Drive\nComment=Fasteda Drive sync client\nExec=" + quoteDesktopExec(exe) + "\nIcon=fasteda-drive\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
		return os.WriteFile(filepath.Join(dir, "fasteda-drive.desktop"), []byte(desktop), 0o644)
	case "darwin":
		dir := filepath.Join(homeDir(), "Library", "LaunchAgents")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.fasteda.drive</string>
<key>ProgramArguments</key><array><string>` + exe + `</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`
		return os.WriteFile(filepath.Join(dir, "com.fasteda.drive.plist"), []byte(plist), 0o644)
	case "windows":
		return exec.Command("reg", "add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "FastedaDrive", "/t", "REG_SZ", "/d", `"`+exe+`"`, "/f").Run()
	}
	return fmt.Errorf("unsupported OS: %s", runtime.GOOS)
}

// autostartEnabled reports whether the login-time launcher is currently registered.
func autostartEnabled() bool {
	switch runtime.GOOS {
	case "linux":
		_, err := os.Stat(filepath.Join(xdgConfigHome(), "autostart", "fasteda-drive.desktop"))
		return err == nil
	case "darwin":
		_, err := os.Stat(filepath.Join(homeDir(), "Library", "LaunchAgents", "com.fasteda.drive.plist"))
		return err == nil
	case "windows":
		return exec.Command("reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "FastedaDrive").Run() == nil
	}
	return false
}

// urlSchemeRegistered reports whether fasteda:// links (web "连接客户端" button) open this client.
func urlSchemeRegistered() bool {
	switch runtime.GOOS {
	case "linux":
		_, err := os.Stat(filepath.Join(xdgDataHome(), "applications", "fasteda-url.desktop"))
		return err == nil
	case "windows":
		return exec.Command("reg", "query", `HKCU\Software\Classes\fasteda`).Run() == nil
	}
	return false
}

func uninstallAutostart() error {
	switch runtime.GOOS {
	case "linux":
		return ignoreNotExist(os.Remove(filepath.Join(xdgConfigHome(), "autostart", "fasteda-drive.desktop")))
	case "darwin":
		return ignoreNotExist(os.Remove(filepath.Join(homeDir(), "Library", "LaunchAgents", "com.fasteda.drive.plist")))
	case "windows":
		_ = exec.Command("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "FastedaDrive", "/f").Run()
		return nil
	}
	return fmt.Errorf("unsupported OS: %s", runtime.GOOS)
}

func ignoreNotExist(err error) error {
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func quoteDesktopExec(p string) string {
	if strings.ContainsAny(p, " \t\"'\\") {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(p) + `"`
	}
	return p
}

// ---------------------------------------------------------------------------
// on-demand file association (.fasteda-cloud) + file-manager actions
// ---------------------------------------------------------------------------

const mimeXML = `<?xml version="1.0" encoding="UTF-8"?>
<mime-info xmlns="http://www.freedesktop.org/standards/shared-mime-info">
  <mime-type type="application/x-fasteda-cloud">
    <comment>Fasteda cloud-only file</comment>
    <comment xml:lang="zh_CN">Fasteda 云端文件（在网页端打开）</comment>
    <glob pattern="*.fasteda-cloud"/>
    <icon name="fasteda-drive"/>
  </mime-type>
</mime-info>
`

func installDesktopIntegration() ([]string, error) {
	exe := selfExe()
	var done []string
	switch runtime.GOOS {
	case "linux":
		data := xdgDataHome()
		if err := installIcons(data); err == nil {
			done = append(done, "应用图标 fasteda-drive（Fasteda 标志 + D）")
		}
		mimeDir := filepath.Join(data, "mime", "packages")
		appDir := filepath.Join(data, "applications")
		for _, d := range []string{mimeDir, appDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return done, err
			}
		}
		if err := os.WriteFile(filepath.Join(mimeDir, "fasteda-cloud.xml"), []byte(mimeXML), 0o644); err != nil {
			return done, err
		}
		done = append(done, "MIME 类型 application/x-fasteda-cloud")
		desktop := "[Desktop Entry]\nType=Application\nName=Fasteda Drive（在网页端打开）\nNoDisplay=true\nExec=" +
			quoteDesktopExec(exe) + " open %f\nMimeType=application/x-fasteda-cloud;\nIcon=fasteda-drive\nTerminal=false\n"
		if err := os.WriteFile(filepath.Join(appDir, "fasteda-open.desktop"), []byte(desktop), 0o644); err != nil {
			return done, err
		}
		if bin, err := exec.LookPath("update-mime-database"); err == nil {
			_ = exec.Command(bin, filepath.Join(data, "mime")).Run()
		}
		if bin, err := exec.LookPath("update-desktop-database"); err == nil {
			_ = exec.Command(bin, appDir).Run()
		}
		if bin, err := exec.LookPath("xdg-mime"); err == nil {
			_ = exec.Command(bin, "default", "fasteda-open.desktop", "application/x-fasteda-cloud").Run()
		}
		done = append(done, "双击 .fasteda-cloud 文件在网页端编辑器中打开（不下载）")
		urlDesktop := "[Desktop Entry]\nType=Application\nName=Fasteda Drive（网页连接）\nNoDisplay=true\nExec=" +
			quoteDesktopExec(exe) + " handle-url %u\nMimeType=x-scheme-handler/fasteda;\nIcon=fasteda-drive\nTerminal=false\n"
		if err := os.WriteFile(filepath.Join(appDir, "fasteda-url.desktop"), []byte(urlDesktop), 0o644); err == nil {
			if bin, err := exec.LookPath("xdg-mime"); err == nil {
				_ = exec.Command(bin, "default", "fasteda-url.desktop", "x-scheme-handler/fasteda").Run()
			}
			done = append(done, "fasteda:// 链接：网页点击「连接客户端」自动登录")
		}
		// Nautilus / Nemo / Caja context-menu scripts
		for _, base := range []string{
			filepath.Join(data, "nautilus", "scripts"),
			filepath.Join(xdgConfigHome(), "nemo", "scripts"),
			filepath.Join(xdgConfigHome(), "caja", "scripts"),
		} {
			if st, err := os.Stat(filepath.Dir(base)); err != nil || !st.IsDir() {
				if !strings.Contains(base, "nautilus") {
					continue
				}
			}
			if err := os.MkdirAll(base, 0o755); err != nil {
				continue
			}
			script := func(verb string) string {
				return "#!/bin/sh\n# Fasteda Drive\nIFS='\n'\nfor f in $NAUTILUS_SCRIPT_SELECTED_FILE_PATHS $NEMO_SCRIPT_SELECTED_FILE_PATHS $CAJA_SCRIPT_SELECTED_FILE_PATHS; do\n  [ -n \"$f\" ] && " +
					quoteSh(exe) + " " + verb + " \"$f\"\ndone\n"
			}
			_ = os.WriteFile(filepath.Join(base, "Fasteda - 始终保留在本设备"), []byte(script("pin")), 0o755)
			_ = os.WriteFile(filepath.Join(base, "Fasteda - 释放本地空间"), []byte(script("free")), 0o755)
			done = append(done, "文件管理器右键脚本 → "+base)
		}
	case "windows":
		cmd := `"` + exe + `" open "%1"`
		for _, a := range [][]string{
			{"add", `HKCU\Software\Classes\.fasteda-cloud`, "/ve", "/d", "FastedaCloudFile", "/f"},
			{"add", `HKCU\Software\Classes\FastedaCloudFile`, "/ve", "/d", "Fasteda 云端文件", "/f"},
			{"add", `HKCU\Software\Classes\FastedaCloudFile\shell\open\command`, "/ve", "/d", cmd, "/f"},
		} {
			if err := exec.Command("reg", a...).Run(); err != nil {
				return done, err
			}
		}
		done = append(done, "双击 .fasteda-cloud 文件在网页端编辑器中打开（不下载）")
		urlCmd := `"` + exe + `" handle-url "%1"`
		for _, a := range [][]string{
			{"add", `HKCU\Software\Classes\fasteda`, "/ve", "/d", "URL:Fasteda Drive", "/f"},
			{"add", `HKCU\Software\Classes\fasteda`, "/v", "URL Protocol", "/t", "REG_SZ", "/d", "", "/f"},
			{"add", `HKCU\Software\Classes\fasteda\shell\open\command`, "/ve", "/d", urlCmd, "/f"},
		} {
			if err := exec.Command("reg", a...).Run(); err != nil {
				return done, err
			}
		}
		done = append(done, "fasteda:// 链接：网页点击「连接客户端」自动登录")
	default:
		return done, fmt.Errorf("该系统暂不支持文件关联（%s）：云端文件可在控制面板中下载", runtime.GOOS)
	}
	return done, nil
}

// installIcons registers the Fasteda logo as the "fasteda-drive" theme icon (launcher, autostart, MIME type).
func installIcons(dataHome string) error {
	for _, sz := range []int{32, 64, 128, 256} {
		dir := filepath.Join(dataHome, "icons", "hicolor", fmt.Sprintf("%dx%d", sz, sz), "apps")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "fasteda-drive.png"), brand.PNG(sz, true), 0o644); err != nil {
			return err
		}
	}
	if bin, err := exec.LookPath("gtk-update-icon-cache"); err == nil {
		_ = exec.Command(bin, "-f", "-t", filepath.Join(dataHome, "icons", "hicolor")).Run()
	}
	return nil
}

func quoteSh(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
