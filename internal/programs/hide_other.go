//go:build !windows

package programs

import "os/exec"

func hide(*exec.Cmd) {}
