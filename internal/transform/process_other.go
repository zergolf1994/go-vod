//go:build !windows

package transform

import "os/exec"

func hideProcess(cmd *exec.Cmd) {}
