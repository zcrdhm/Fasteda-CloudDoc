//go:build !(linux || windows || (darwin && cgo))

package main

func runNativeTray(app *TrayApp) bool { return false }
func quitNativeTray()                 {}
