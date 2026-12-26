// Package run은 작업 하나를 에이전트에게 맡기고 결과를 직접 판정한다.
package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hiidy/agentorio/internal/config"
	"github.com/hiidy/agentorio/internal/proc"
	"github.com/hiidy/agentorio/internal/repo"
	"github.com/hiidy/agentorio/internal/task"
)

// Status는 작업의 판정 결과다.
type Status string

const (
	Passed       Status = "passed"
	AgentFailed  Status = "agent_failed"  // 에이전트가 오류로 끝남
	NoChange     Status = "no_change"     // 끝났다고 하지만 바뀐 것이 없음
	VerifyFailed Status = "verify_failed" // verify 명령이 실패함
	TimedOut     Status = "timed_out"
	Violation    Status = "violation" // 보호 경로나 브랜치 규칙을 어김
)

// Result는 사람과 다른 프로그램이 함께 읽는 판정 결과다.
type Result struct {
	Task     string `json:"task"`
	Status   Status `json:"status"`
	Reason   string `json:"reason,omitempty"`
	Branch   string `json:"branch"`
	Worktree string `json:"worktree"`
	Base     string `json:"base"`
	Commit   string `json:"commit,omitempty"` // 판정한 바로 그 커밋
	Files    int    `json:"files"`
	Added    int    `json:"added"`
	Deleted  int    `json:"deleted"`
	Log      string `json:"log"` // 판정과 가장 관련 있는 로그
}

// Task는 작업을 끝까지 실행한다. 작업이 실패한 것은 Result로,
// 판정 자체를 할 수 없는 문제는 error로 돌려준다.
func Task(ctx context.Context, r repo.Repo, c config.Config, t task.Task, runner proc.Runner) (Result, error) {
	if _, err := exec.LookPath(c.Worker[0]); err != nil {
		return Result{}, fmt.Errorf("worker를 실행할 수 없습니다. 설치하거나 %s의 worker를 바꾸세요: %w", config.File, err)
	}
	if err := r.CheckIdentity(); err != nil {
		return Result{}, err
	}
	base, err := r.Create(t.ID)
	if err != nil {
		return Result{}, err
	}
	timeout := c.Timeout
	if t.Timeout > 0 {
		timeout = t.Timeout
	}
	wt, logs := r.Worktree(t.ID), r.LogDir(t.ID)
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return Result{}, err
	}
	res := Result{Task: t.ID, Branch: repo.Branch(t.ID), Worktree: wt, Base: base}
	fail := func(s Status, format string, args ...any) (Result, error) {
		res.Status, res.Reason = s, fmt.Sprintf(format, args...)
		return res, nil
	}

	// 1. 구현
	promptPath := filepath.Join(logs, "prompt.md")
	if err := os.WriteFile(promptPath, []byte(prompt(t)), 0o644); err != nil {
		return Result{}, err
	}
	res.Log = filepath.Join(logs, "agent.log")
	err = step(ctx, runner, timeout, proc.Cmd{Dir: wt, Args: c.Worker, Stdin: promptPath, Log: res.Log})
	var exit *exec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fail(TimedOut, "에이전트가 %s 안에 끝나지 않았습니다", timeout)
	case errors.As(err, &exit):
		return fail(AgentFailed, "에이전트가 오류로 끝났습니다 (%s)", exit)
	case err != nil:
		return Result{}, err
	}

	// 2. 커밋과 변경 범위 확인. 에이전트의 보고는 보지 않는다.
	branch, err := repo.CurrentBranch(wt)
	if err != nil {
		return Result{}, err
	}
	if branch != res.Branch {
		return fail(Violation, "에이전트가 브랜치를 %q로 바꿨습니다", branch)
	}
	dirty, err := repo.Dirty(wt)
	if err != nil {
		return Result{}, err
	}
	if dirty {
		if err := repo.CommitAll(wt, t.ID+": "+t.Title); err != nil {
			return Result{}, err
		}
	}
	if res.Commit, err = repo.Head(wt); err != nil {
		return Result{}, err
	}
	if !repo.Descends(wt, base, res.Commit) {
		return fail(Violation, "에이전트가 기준 커밋 이전의 기록을 바꿨습니다")
	}
	changes, err := repo.Changes(wt, base, res.Commit)
	if err != nil {
		return Result{}, err
	}
	if len(changes) == 0 {
		return fail(NoChange, "에이전트는 끝났지만 바뀐 파일이 없습니다")
	}
	for _, ch := range changes {
		res.Files++
		res.Added += ch.Added
		res.Deleted += ch.Deleted
	}
	if hit := protectedHits(changes, c.Protected); len(hit) > 0 {
		return fail(Violation, "보호된 경로를 바꿨습니다: %s", strings.Join(hit, ", "))
	}

	// 3. 검증. 명령은 원래 저장소의 작업 파일에서 읽었으므로 에이전트가 바꿀 수 없다.
	res.Log = filepath.Join(logs, "verify.log")
	err = step(ctx, runner, timeout, proc.Cmd{Dir: wt, Args: []string{"sh", "-c", t.Verify}, Log: res.Log})
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fail(TimedOut, "verify가 %s 안에 끝나지 않았습니다", timeout)
	case errors.As(err, &exit):
		return fail(VerifyFailed, "verify가 실패했습니다 (%s): %s", exit, t.Verify)
	case err != nil:
		return Result{}, err
	}
	if head, err := repo.Head(wt); err != nil {
		return Result{}, err
	} else if head != res.Commit {
		return fail(Violation, "verify를 실행하는 동안 커밋이 바뀌었습니다")
	}
	res.Status = Passed
	return res, nil
}

func step(ctx context.Context, runner proc.Runner, timeout time.Duration, c proc.Cmd) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return runner.Run(ctx, c)
}

// protectedHits는 바뀐 파일 중 보호된 경로를 고른다. 작업 파일과 설정은 항상 보호한다.
func protectedHits(changes []repo.Change, extra []string) []string {
	rules := append([]string{task.Dir + "/", config.File}, extra...)
	var hits []string
	for _, ch := range changes {
		for _, rule := range rules {
			if ch.Path == rule || strings.HasSuffix(rule, "/") && strings.HasPrefix(ch.Path, rule) {
				hits = append(hits, ch.Path)
				break
			}
		}
	}
	return hits
}

func prompt(t task.Task) string {
	return fmt.Sprintf(`# %s: %s

%s

## 규칙
- 이 작업에 필요한 것만 바꾸세요. 다른 문제를 발견하면 고치지 말고 마지막에 적으세요.
- 동작을 바꾸면 그 동작을 확인하는 테스트도 함께 바꾸세요.
- 통과시키려고 테스트를 지우거나 약하게 만들지 마세요.
- 현재 디렉터리와 현재 브랜치에서만 작업하세요. 커밋은 하지 않아도 됩니다.
- %s/ 디렉터리와 %s 파일은 바꾸지 마세요.

끝나면 다음 명령으로 결과를 판정합니다.

    %s
`, t.ID, t.Title, t.Body, task.Dir, config.File, t.Verify)
}
