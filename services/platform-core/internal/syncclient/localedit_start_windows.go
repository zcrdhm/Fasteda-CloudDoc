//go:build windows

package syncclient

import "os/exec"

func defaultStart(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

var startCommand = defaultStart
