//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detachTerminal starts the command in its own session, so it can't open /dev/tty
func detachTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
