//go:build !windows && !linux

package main

import "os/exec"

// On other systems only Ctrl+C (stopAll) ends the children.
func prepareChild(cmd *exec.Cmd) {}

func adoptChild(cmd *exec.Cmd) {}
