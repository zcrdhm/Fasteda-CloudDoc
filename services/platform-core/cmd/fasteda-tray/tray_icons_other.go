//go:build !linux

package main

import "fyne.io/systray"

func applyTrayIcon(state string, frame int) {
	systray.SetIcon(trayIcon(state, frame))
}
