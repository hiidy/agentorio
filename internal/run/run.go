// Package run은 작업 하나를 에이전트에게 맡기고, 판정하고, 리뷰를 거쳐 다음 단계로 보낸다.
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
	"github.com/hiidy/agentorio/internal/review"
	"github.com/hiidy/agentorio/internal/store"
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
	Violation    Status = "violation"   // 보호 경로나 브랜치 규칙을 어김
	NeedsHuman   Status = "needs_human" // verify는 통과했지만 사람이 확인해야 함
)

// Result는 사람과 다른 프로그램이 함께 읽는 판정 결과다.
type Result struct {
	Task     string          `json:"task"`
	Title    string          `json:"title"`
	Status   Status          `json:"status"`
	Reason   string          `json:"reason,omitempty"`
	Branch   string          `json:"branch"`
	Worktree string          `json:"worktree"`
	Base     string          `json:"base"`
	Commit   string          `json:"commit,omitempty"` // 판정한 바로 그 커밋
	Files    int             `json:"files"`
	Added    int             `json:"added"`
	Deleted  int             `json:"deleted"`
	Log      string          `json:"log"`    // 판정과 가장 관련 있는 로그
	Rounds   int             `json:"rounds"` // 사람 없이 되돌려 보내 고친 횟수
	Review   *review.Verdict `json:"review,omitempty"`
}

// attempt는 에이전트를 한 번 실행하고 변경과 verify를 확인한다. 작업이 실패한 것은
// Result로, 판정 자체를 할 수 없는 문제는 error로 돌려준다. mail은 prompt에 넣은 메일이다.
func (e Env) attempt(ctx context.Context, t task.Task, base, logs string, args []string, prompt string, mail []store.Message) (Result, error) {
	timeout, res := e.timeout(t), e.blank(t, base, "")
	wt := res.Worktree
	fail := func(s Status, format string, args ...any) (Result, error) {
		res.Status, res.Reason = s, fmt.Sprintf(format, args...)
		return res, nil
	}

	// 1. 구현
	promptPath := filepath.Join(logs, "prompt.md")
	if err := os.WriteFile(promptPath, []byte(prompt), 0o644); err != nil {
		return res, err
	}
	res.Log = filepath.Join(logs, "agent.log")
	err := step(ctx, e.Runner, timeout, proc.Cmd{Dir: wt, Args: args, Stdin: promptPath, Log: res.Log, Lock: e.lock})
	var exit *exec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fail(TimedOut, "에이전트가 %s 안에 끝나지 않았습니다", timeout)
	case errors.As(err, &exit):
		return fail(AgentFailed, "에이전트가 오류로 끝났습니다 (%s)", exit)
	case err != nil:
		return res, err
	}
	// 오류나 시간 초과로 끝났으면 메일을 읽었는지 알 수 없다. 남겨 두면 다음 실행에 다시 전한다.
	if err := e.Store.Delivered(mail); err != nil {
		return res, err
	}

	// 2. 커밋과 변경 범위 확인. 에이전트의 보고는 보지 않는다.
	branch, err := repo.CurrentBranch(wt)
	if err != nil {
		return res, err
	}
	if branch != res.Branch {
		return fail(Violation, "에이전트가 브랜치를 %q로 바꿨습니다", branch)
	}
	dirty, err := repo.Dirty(wt)
	if err != nil {
		return res, err
	}
	if dirty {
		if err := repo.CommitAll(wt, t.ID+": "+t.Title); err != nil {
			return res, err
		}
	}
	if res.Commit, err = repo.Head(wt); err != nil {
		return res, err
	}
	if !repo.Descends(wt, base, res.Commit) {
		return fail(Violation, "에이전트가 기준 커밋 이전의 기록을 바꿨습니다")
	}
	changes, err := repo.Changes(wt, base, res.Commit)
	if err != nil {
		return res, err
	}
	if len(changes) == 0 {
		return fail(NoChange, "에이전트는 끝났지만 바뀐 파일이 없습니다")
	}
	for _, ch := range changes {
		res.Files++
		res.Added += ch.Added
		res.Deleted += ch.Deleted
	}
	if hit := protectedHits(changes, e.Config.Protected); len(hit) > 0 {
		return fail(Violation, "보호된 경로를 바꿨습니다: %s", strings.Join(hit, ", "))
	}

	// 3. 검증. 명령은 원래 저장소의 작업 파일에서 읽었으므로 에이전트가 바꿀 수 없다.
	if err := e.Store.SetPhase(t.ID, store.Verifying); err != nil {
		return res, err
	}
	res.Log = filepath.Join(logs, "verify.log")
	err = step(ctx, e.Runner, timeout, proc.Cmd{Dir: wt, Args: []string{"sh", "-c", t.Verify}, Log: res.Log, Lock: e.lock})
	// verify가 만든 파일이 다음 커밋에 섞이지 않게 한다. 에이전트의 변경은 이미 커밋했다.
	if err := repo.Restore(wt); err != nil {
		return res, err
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fail(TimedOut, "verify가 %s 안에 끝나지 않았습니다", timeout)
	case errors.As(err, &exit):
		return fail(VerifyFailed, "verify가 실패했습니다 (%s): %s", exit, t.Verify)
	case err != nil:
		return res, err
	}
	if head, err := repo.Head(wt); err != nil {
		return res, err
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
