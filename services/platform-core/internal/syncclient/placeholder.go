package syncclient

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// PlaceholderSuffix marks an on-demand ("cloud only") file. The stub is a tiny JSON file named
// "<real name>.fasteda-cloud"; opening it (via the registered handler) downloads the real file.
const PlaceholderSuffix = ".fasteda-cloud"

type placeholderFile struct {
	V      int    `json:"v"`
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
	Hash   string `json:"hash"`
	Size   int64  `json:"size"`
	// WebOnly：禁止下载的文件。这类 stub 不能被下载到本地，只能通过网页端编辑器打开。
	WebOnly bool `json:"web_only,omitempty"`
}

// ErrWebOnly 表示该文件禁止下载到本地。
var ErrWebOnly = errors.New("该文件禁止下载，请在网页端打开")

func IsPlaceholderPath(p string) bool { return strings.HasSuffix(p, PlaceholderSuffix) }

func writePlaceholder(realAbs string, p placeholderFile) error {
	p.V = 1
	b, _ := json.Marshal(p)
	if err := os.MkdirAll(filepath.Dir(realAbs), 0o755); err != nil {
		return err
	}
	tmp := realAbs + PlaceholderSuffix + ".fasteda-tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, realAbs+PlaceholderSuffix)
}

func readPlaceholder(stubAbs string) (placeholderFile, error) {
	var p placeholderFile
	b, err := os.ReadFile(stubAbs)
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(b, &p)
	return p, err
}

// OpenPath opens a file with the desktop's default application.
func OpenPath(p string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", p).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", p).Start()
	default:
		return exec.Command("xdg-open", p).Start()
	}
}

func desktopNotify(title, body string) {
	switch runtime.GOOS {
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return
		}
		if bin, err := exec.LookPath("notify-send"); err == nil {
			_ = exec.Command(bin, "-a", "Fasteda Drive", "-i", "fasteda-drive", title, body).Start()
		}
	case "darwin":
		esc := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) }
		_ = exec.Command("osascript", "-e", `display notification "`+esc(body)+`" with title "`+esc(title)+`"`).Start()
	}
}
