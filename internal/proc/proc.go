// Package proc는 에이전트와 검증 명령을 실행한다.
package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// Cmd는 실행할 명령 하나다.
type Cmd struct {
	Dir   string
	Args  []string
	Stdin string // 표준 입력으로 줄 파일. 비어 있으면 입력이 없다
	Log   string // 표준 출력과 오류를 함께 저장할 파일
	Out   string // 비어 있지 않으면 표준 출력만 따로 저장할 파일
	Lock  *Lock  // 명령이 끝날 때까지 함께 쥘 잠금. 없으면 nil이다
}

// Runner는 명령을 어디서 실행할지 정한다. 지금은 이 머신(Local)뿐이다.
type Runner interface {
	// Run은 ctx가 먼저 끝나면 ctx.Err()을, 명령이 실패하면 *exec.ExitError를 돌려준다.
	Run(ctx context.Context, c Cmd) error
}

// Local은 이 머신에서 명령을 실행한다.
type Local struct{}

// Run은 명령이 끝나면 그 명령이 띄운 자식 프로세스까지 정리한다.
func (Local) Run(ctx context.Context, c Cmd) error {
	log, err := os.Create(c.Log)
	if err != nil {
		return err
	}
	defer log.Close()

	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir = c.Dir
	cmd.Stdout, cmd.Stderr = log, log
	if c.Out != "" {
		out, err := os.Create(c.Out)
		if err != nil {
			return err
		}
		defer out.Close()
		cmd.Stdout = out
	}
	if c.Stdin != "" {
		in, err := os.Open(c.Stdin)
		if err != nil {
			return err
		}
		defer in.Close()
		cmd.Stdin = in
	}
	if c.Lock != nil {
		cmd.ExtraFiles = []*os.File{c.Lock.file}
	}
	setGroup(cmd)
	cmd.Cancel = func() error { return killGroup(cmd) }
	cmd.WaitDelay = 5 * time.Second

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s 실행 실패: %w", c.Args[0], err)
	}
	err = cmd.Wait()
	_ = killGroup(cmd) // 남은 자식이 없으면 실패하는 것이 정상이다
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
