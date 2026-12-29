//go:build !windows

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// lendTerminal starts the command in the foreground of the terminal, in a process group of its own.
// Without this, Ctrl+C also ends the c8y which started this program: the shell comes back, and both
// read the same keys. The returned function takes the terminal back when the command has ended
func lendTerminal(cmd *exec.Cmd, tty int) (takeBack func()) {
	before, err := unix.IoctlGetTermios(tty, getTermios)
	if err != nil {
		return func() {}
	}
	// if the terminal was left in the raw mode by another program, lines do not start at the left
	before.Oflag |= unix.OPOST | unix.ONLCR
	before.Iflag |= unix.ICRNL
	before.Lflag |= unix.ICANON | unix.ECHO | unix.ISIG | unix.IEXTEN
	_ = unix.IoctlSetTermios(tty, setTermios, before)

	cmd.SysProcAttr = &syscall.SysProcAttr{Foreground: true, Ctty: tty}
	// the shell does not know this group, so nobody could continue it after Ctrl+Z. The command
	// inherits that the signal is ignored. In a connected session the key goes to the device
	signal.Ignore(unix.SIGTSTP)
	return func() {
		signal.Reset(unix.SIGTSTP)
		// a program in the background is stopped if it changes the terminal, unless it ignores this
		signal.Ignore(unix.SIGTTOU)
		_ = unix.IoctlSetPointerInt(tty, unix.TIOCSPGRP, unix.Getpgrp())
		// this also drops the keys which nobody has read
		_ = unix.IoctlSetTermios(tty, setTermiosFlush, before)
		signal.Reset(unix.SIGTTOU)
	}
}

func wasInterrupted(state *os.ProcessState) bool {
	if state == nil {
		return false
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGINT
}
