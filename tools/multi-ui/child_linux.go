package main

import (
	"os/exec"
	"syscall"
)

// prepareChild asks Linux to kill the child when multi-ui exits in any way.
func prepareChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

func adoptChild(cmd *exec.Cmd) {}
