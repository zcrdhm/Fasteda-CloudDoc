//go:build !linux

package main

func trayHostAvailable() (bool, string) { return true, "" }
