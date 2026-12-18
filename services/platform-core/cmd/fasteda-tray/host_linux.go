//go:build linux

package main

import (
	"errors"

	"github.com/godbus/dbus/v5"
)

// trayHostAvailable checks that a StatusNotifierWatcher exists on the session bus; without one
// (stock GNOME) the icon would be created but never displayed.
func trayHostAvailable() (bool, string) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return false, "无法连接 D-Bus 会话总线: " + err.Error()
	}
	for _, name := range []string{"org.kde.StatusNotifierWatcher", "org.freedesktop.StatusNotifierWatcher"} {
		var has bool
		if err := conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, name).Store(&has); err == nil && has {
			return true, ""
		}
	}
	return false, errors.New("桌面没有 StatusNotifier 托盘宿主（GNOME 请安装/启用 AppIndicator 扩展: gnome-shell-extension-appindicator）；已改为仅运行控制面板与同步引擎").Error()
}
