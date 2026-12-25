//go:build !unix

package tools

import "os/exec"

func killProcessGroupOnCancel(*exec.Cmd) {}
