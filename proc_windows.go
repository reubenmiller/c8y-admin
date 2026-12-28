package main

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// detachTerminal starts the command without a console, so it can't open CON
func detachTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}
