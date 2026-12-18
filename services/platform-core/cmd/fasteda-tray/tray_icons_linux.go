//go:build linux

package main

import (
	"os"
	"path/filepath"
	"sync"

	"fyne.io/systray"
)

// On GNOME AppIndicator, IconName + IconThemePath scales to the panel size correctly;
// IconPixmap alone often renders visually smaller than neighboring theme-based icons.

var (
	trayThemeOnce sync.Once
	trayThemeDir  string
)

func ensureTrayTheme() string {
	trayThemeOnce.Do(func() {
		dir, err := os.UserCacheDir()
		if err != nil || dir == "" {
			dir = os.TempDir()
		}
		trayThemeDir = filepath.Join(dir, "fasteda-drive", "tray-icons")
		_ = os.MkdirAll(trayThemeDir, 0o755)
		// Flat directory of PNGs (same layout Chromium/Cursor uses for StatusNotifier).
		for _, st := range []string{"idle", "syncing", "paused", "error", "unconfigured"} {
			for _, frame := range []int{0, 1, 2, 3, 4, 5, 6, 7} {
				if st != "syncing" && frame > 0 {
					continue
				}
				name := trayThemeName(st, frame)
				// Publish both a 24px (1x panel) and 48px (@2x) copy; GTK picks by panel scale.
				_ = os.WriteFile(filepath.Join(trayThemeDir, name+".png"), trayIconSized(st, frame, 48), 0o644)
			}
		}
		systray.SetIconThemePath(trayThemeDir)
	})
	return trayThemeDir
}

func trayThemeName(state string, frame int) string {
	if state == "syncing" {
		return "fasteda-tray-syncing-" + string(rune('0'+frame%syncFrames))
	}
	return "fasteda-tray-" + state
}

// applyTrayIcon updates both IconPixmap (fallback) and IconName (preferred on GNOME).
func applyTrayIcon(state string, frame int) {
	ensureTrayTheme()
	systray.SetIcon(trayIcon(state, frame))
	systray.SetIconName(trayThemeName(state, frame))
}
