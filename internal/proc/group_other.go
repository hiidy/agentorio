//go:build !unix

package proc

import "os/exec"

func setGroup(*exec.Cmd) {}

// Detach는 이 시스템에서 할 일이 없다.
func Detach(*exec.Cmd) {}

// 프로세스 그룹이 없는 시스템에서는 직접 띄운 프로세스만 종료한다.
func killGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }
