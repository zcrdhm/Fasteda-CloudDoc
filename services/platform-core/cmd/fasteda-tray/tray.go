//go:build linux || windows || (darwin && cgo)

package main

import (
	"fmt"
	"sync/atomic"
	"time"

	"fyne.io/systray"

	"github.com/fasteda/drive/internal/syncclient"
)

var stateLabel = map[string]string{
	"idle":         "已是最新",
	"syncing":      "正在同步…",
	"paused":       "同步已暂停",
	"unconfigured": "未登录",
	"error":        "同步异常",
}

const recentSlots = 5

// runNativeTray shows the tray icon and blocks until Quit. It returns false when no tray host
// is available (e.g. no StatusNotifier watcher on GNOME without the AppIndicator extension).
func runNativeTray(app *TrayApp) bool {
	if ok, why := trayHostAvailable(); !ok {
		fmt.Println("托盘不可用:", why)
		return false
	}

	var state atomic.Value
	state.Store("unconfigured")
	done := make(chan struct{})

	onReady := func() {
		applyTrayIcon("unconfigured", 0)
		systray.SetTitle("Fasteda Drive")
		systray.SetTooltip("Fasteda Drive")
		systray.SetOnTapped(app.OpenControlPanel)

		mStatus := systray.AddMenuItem("Fasteda Drive", "")
		mStatus.Disable()
		mCurrent := systray.AddMenuItem("", "")
		mCurrent.Disable()
		mCurrent.Hide()
		systray.AddSeparator()
		mSync := systray.AddMenuItem("立即同步", "")
		mPause := systray.AddMenuItem("暂停同步", "")
		systray.AddSeparator()
		mDir := systray.AddMenuItem("打开同步文件夹", "")
		mWeb := systray.AddMenuItem("打开网页版云盘", "")
		mPanel := systray.AddMenuItem("控制面板与设置…", "")
		mAuto := systray.AddMenuItemCheckbox("开机自动启动", "登录系统后自动运行 Fasteda Drive", autostartEnabled())
		mUpdate := systray.AddMenuItem("检查更新…", "")
		mRecent := systray.AddMenuItem("最近活动", "")
		recent := make([]*systray.MenuItem, recentSlots)
		for i := range recent {
			recent[i] = mRecent.AddSubMenuItem("", "")
			recent[i].Disable()
			recent[i].Hide()
		}
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("退出", "")

		apply := func(st syncclient.StatusSnapshot) {
			// Logged-out / expired logins must look different from a normal (paused, idle...) state.
			vis := st.State
			label := stateLabel[st.State]
			switch {
			case !st.LoggedIn:
				vis, label = "unconfigured", "未登录"
			case st.AuthExpired:
				vis, label = "error", "登录已过期，请重新登录"
			}
			state.Store(vis)
			if vis != "syncing" {
				applyTrayIcon(vis, 0)
			}
			if label == "" {
				label = st.State
			}
			if st.LoggedIn && st.UserEmail != "" {
				label = st.UserEmail + " · " + label
			}
			mStatus.SetTitle(label)
			if st.LoggedIn {
				mSync.Enable()
				mPause.Enable()
			} else {
				mSync.Disable()
				mPause.Disable()
			}
			tip := "Fasteda Drive — " + label
			if st.LoggedIn && st.State == "error" && st.LastError != "" {
				tip += "：" + st.LastError
			} else if st.LastSyncAt != "" && st.State == "idle" {
				tip += "（" + st.LastSyncAt + "）"
			}
			systray.SetTooltip(tip)
			if st.Current != "" {
				mCurrent.SetTitle("↻ " + trimMiddle(st.Current, 40))
				mCurrent.Show()
			} else {
				mCurrent.Hide()
			}
			if st.Paused {
				mPause.SetTitle("恢复同步")
			} else {
				mPause.SetTitle("暂停同步")
			}
			for i, m := range recent {
				if i < len(st.Logs) {
					l := st.Logs[i]
					txt := l.Time + " " + actionLabel(l.Action) + " " + trimMiddle(l.Path, 30)
					if l.Path == "" {
						txt = l.Time + " " + trimMiddle(l.Message, 40)
					}
					m.SetTitle(txt)
					m.Show()
				} else {
					m.Hide()
				}
			}
		}
		app.Engine.SetStatusCallback(apply)
		apply(app.Engine.Snapshot())

		// syncing animation
		go func() {
			t := time.NewTicker(250 * time.Millisecond)
			defer t.Stop()
			frame := 0
			for {
				select {
				case <-done:
					return
				case <-t.C:
					if s, _ := state.Load().(string); s == "syncing" {
						frame = (frame + 1) % syncFrames
						applyTrayIcon("syncing", frame)
					}
				}
			}
		}()

		go func() {
			for {
				select {
				case <-mSync.ClickedCh:
					app.TriggerSync()
				case <-mPause.ClickedCh:
					app.TogglePause()
				case <-mDir.ClickedCh:
					app.OpenLocalDir()
				case <-mWeb.ClickedCh:
					app.OpenWebDrive()
				case <-mPanel.ClickedCh:
					app.OpenControlPanel()
				case <-mUpdate.ClickedCh:
					_ = syncclient.OpenPath("http://" + app.PanelAddr + "/#about")
				case <-mAuto.ClickedCh:
					var err error
					if mAuto.Checked() {
						err = uninstallAutostart()
					} else {
						err = installAutostart()
					}
					if err == nil && autostartEnabled() {
						mAuto.Check()
					} else {
						mAuto.Uncheck()
					}
				case <-mQuit.ClickedCh:
					systray.Quit()
					return
				case <-done:
					return
				}
			}
		}()
	}
	systray.Run(onReady, func() { close(done) })
	return true
}

func quitNativeTray() { systray.Quit() }

func actionLabel(a string) string {
	switch a {
	case "upload":
		return "上传"
	case "download":
		return "下载"
	case "conflict":
		return "冲突"
	case "move":
		return "移动"
	case "placeholder":
		return "云端"
	case "delete_local", "delete_remote":
		return "删除"
	case "error":
		return "错误"
	}
	return "•"
}

func trimMiddle(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	keep := (n - 1) / 2
	return string(r[:keep]) + "…" + string(r[len(r)-(n-1-keep):])
}
