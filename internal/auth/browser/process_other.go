//go:build !linux && !darwin

package browser

import "os/exec"

func ownProcessGroup(*exec.Cmd)      {}
func stopProcessGroup(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
