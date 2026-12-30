//go:build !darwin && !linux

package main

import (
	"errors"
	"os"
	"os/exec"
)

// startPTY: the live check runs on macOS only, where the program's system
// service is a launchd agent.
func startPTY(*exec.Cmd, int) (*os.File, error) {
	return nil, errors.New("the live check runs on macOS only")
}
