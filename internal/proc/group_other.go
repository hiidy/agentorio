//go:build !unix

package proc

import "os/exec"

func setGroup(*exec.Cmd) {}

// 프로세스 그룹이 없는 시스템에서는 직접 띄운 프로세스만 종료한다.
func killGroup(cmd *exec.Cmd) error { return cmd.Process.Kill() }
