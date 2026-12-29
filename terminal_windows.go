package main

import (
	"os"
	"os/exec"
)

// lendTerminal has nothing to do: a console has no process groups for its keys
func lendTerminal(*exec.Cmd, int) func() { return func() {} }

// statusControlC is the exit code of a program which was ended with Ctrl+C
const statusControlC = 0xC000013A

func wasInterrupted(state *os.ProcessState) bool {
	return state != nil && uint32(state.ExitCode()) == statusControlC
}
