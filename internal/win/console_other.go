//go:build !windows

package win

import "os/exec"

func HideConsole(*exec.Cmd) {}
