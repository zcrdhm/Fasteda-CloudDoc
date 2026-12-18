//go:build !windows

package syncclient

import (
	"os/exec"
	"syscall"
)

func defaultStart(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

var startCommand = defaultStart
