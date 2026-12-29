package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
)

// quickEnd is the time in which a connection fails, so that its message is kept on the screen
const quickEnd = 10 * time.Second

// resetTerminal switches off what a program can leave on when its connection breaks: the second
// screen, colors, the scroll area, reports of the mouse, the focus and pasted text, key modes and
// a hidden cursor. The cursor stays where it is
const resetTerminal = "\x1b[?1047l\x1b[!p\x1b[0m\x1b(B\x0f\x1b7\x1b[r\x1b8" +
	"\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1004l\x1b[?1005l\x1b[?1006l\x1b[?1015l\x1b[?2004l\x1b[=0u\x1b[?1l\x1b>\x1b[?7h\x1b[?25h"

// terminalCommand runs a command in the terminal. The keys for signals, e.g. Ctrl+C, are only for
// the command, and the terminal is afterwards as it was before
type terminalCommand struct {
	*exec.Cmd
	title       string // is written first
	keep        bool   // if it fails, its message would be gone with the screen, so it waits for enter
	quick       bool   // it failed at once
	interrupted bool   // with Ctrl+C
}

func (c *terminalCommand) SetStdin(r io.Reader) {
	if c.Stdin == nil {
		c.Stdin = r
	}
}

func (c *terminalCommand) SetStdout(w io.Writer) {
	if c.Stdout == nil {
		c.Stdout = w
	}
}

func (c *terminalCommand) SetStderr(w io.Writer) {
	if c.Stderr == nil {
		c.Stderr = w
	}
}

func (c *terminalCommand) Run() error {
	takeBack := func() {}
	if f, ok := c.Stdin.(term.File); ok && term.IsTerminal(f.Fd()) {
		takeBack = lendTerminal(c.Cmd, int(f.Fd()))
	}
	if c.title != "" {
		_, _ = fmt.Fprintln(c.Stderr, c.title)
	}
	start := time.Now()
	err := c.Cmd.Run()
	takeBack()
	if f, ok := c.Stdout.(term.File); ok && term.IsTerminal(f.Fd()) {
		_, _ = io.WriteString(f, resetTerminal)
	}
	c.interrupted = wasInterrupted(c.ProcessState)
	c.quick = err != nil && !c.interrupted && time.Since(start) < quickEnd
	// ssh ends with 255 if the connection broke, also after a long time
	if c.keep && (c.quick || (err != nil && c.ProcessState != nil && c.ProcessState.ExitCode() == 255)) {
		_, _ = fmt.Fprint(c.Stderr, "\nPress enter to go back ")
		waitForEnter(c.Stdin)
	}
	return err
}

// waitForEnter reads byte by byte, so that nothing of what is typed after it is taken
func waitForEnter(r io.Reader) {
	b := make([]byte, 1)
	for r != nil {
		n, err := r.Read(b)
		if err != nil || (n == 1 && bytes.ContainsAny(b, "\r\n")) {
			return
		}
	}
}

var errInterrupted = errors.New("interrupted")

// connectInTerminal gives the terminal to a connection
func connectInTerminal(cmd *exec.Cmd, title string) tea.Cmd {
	c := &terminalCommand{Cmd: cmd, title: title, keep: true}
	return tea.Exec(c, func(err error) tea.Msg {
		if c.interrupted {
			err = errInterrupted
		}
		return sshMsg{err, c.quick || (c.ProcessState != nil && c.ProcessState.ExitCode() == 255)}
	})
}
