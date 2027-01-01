package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/hiidy/agentorio/internal/config"
	"github.com/hiidy/agentorio/internal/gate"
	"github.com/hiidy/agentorio/internal/proc"
	"github.com/hiidy/agentorio/internal/repo"
	"github.com/hiidy/agentorio/internal/review"
	"github.com/hiidy/agentorio/internal/store"
	"github.com/hiidy/agentorio/internal/task"
)

const (
	// MaxRounds는 사람 없이 구현 에이전트에게 되돌려 보내는 최대 횟수다.
	MaxRounds = 2
	// maxDiff는 한 번에 리뷰시킬 변경의 최대 바이트 수다. 이보다 크면 작업을 더 쪼개야 한다.
	maxDiff = 60_000
)

// 메일을 보낸 쪽이다.
const (
	fromReviewer = "reviewer"
	fromVerify   = "verify"
	fromHuman    = "human"
)

// Env는 작업을 진행하는 데 필요한 것들이다.
type Env struct {
	Repo     repo.Repo
	Config   config.Config
	Store    *store.Store
	Runner   proc.Runner
	Progress func(string) // 사람에게 보여 줄 진행 상황
	lock     *proc.Lock   // 진행하는 동안 에이전트와 함께 쥔다
}

// Start는 새 작업을 만들어 통과하거나, 실패하거나, 사람이 필요할 때까지 진행한다.
func (e Env) Start(ctx context.Context, t task.Task) (Result, error) {
	if err := e.check(); err != nil {
		return Result{}, err
	}
	lock, err := e.acquire(t.ID)
	if err != nil {
		return Result{}, err
	}
	defer lock.Release()
	e.lock = lock
	// worktree 없이 상태만 남은 작업은 지난 실행의 흔적이다.
	if !e.Repo.Exists(t.ID) {
		if err := e.Store.Delete(t.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return Result{}, err
		}
	}
	base, err := e.Repo.Create(t.ID)
	if err != nil {
		return Result{}, err
	}
	first, err := json.Marshal(e.blank(t, base, ""))
	if err != nil {
		return Result{}, err
	}
	if err := e.Store.Begin(t.ID, uuid.NewV4().String(), first); err != nil {
		return Result{}, err
	}
	return e.loop(ctx, t, base, "")
}

// Reject는 사람의 의견을 메일로 보내고 같은 작업을 이어서 진행한다.
func (e Env) Reject(ctx context.Context, t task.Task, reason string) (Result, error) {
	if err := e.check(); err != nil {
		return Result{}, err
	}
	lock, err := e.acquire(t.ID)
	if err != nil {
		return Result{}, err
	}
	defer lock.Release()
	e.lock = lock
	last, err := e.last(t.ID)
	if err != nil {
		return Result{}, err
	}
	if err := e.Store.Reopen(t.ID, store.Message{From: fromHuman, Body: reason}); err != nil {
		return Result{}, err
	}
	return e.loop(ctx, t, last.Base, last.Commit)
}

// Accept는 사람이 확인한 바로 그 커밋을 승인한다. commit은 사람이 화면에서 본 커밋이고,
// 비어 있으면 마지막으로 판정한 커밋이다.
func (e Env) Accept(id, commit string) (Result, error) {
	if _, err := e.Store.Get(id); err != nil { // 없는 ID로 잠금 파일을 만들지 않는다
		return Result{}, err
	}
	lock, err := e.acquire(id)
	if err != nil {
		return Result{}, err
	}
	defer lock.Release()
	res, err := e.last(id)
	if err != nil {
		return Result{}, err
	}
	if commit != "" && res.Commit != commit {
		return Result{}, fmt.Errorf("%s가 화면에 보인 뒤에 다시 판정되었습니다. 새 결과를 확인하고 승인하세요", id)
	}
	if res.Status != NeedsHuman {
		return Result{}, fmt.Errorf("%s는 확인을 기다리는 작업이 아닙니다 (%s)", id, res.Status)
	}
	head, err := repo.Head(res.Worktree)
	if err != nil {
		return Result{}, err
	}
	dirty, err := repo.Dirty(res.Worktree)
	if err != nil {
		return Result{}, err
	}
	if head != res.Commit || dirty {
		return Result{}, fmt.Errorf("%s가 판정한 뒤에 바뀌었습니다. 'orio reject %s \"바뀐 내용을 확인해 주세요\"'로 다시 판정하세요", id, id)
	}
	res.Status, res.Reason = Passed, ""
	data, err := json.Marshal(res)
	if err != nil {
		return Result{}, err
	}
	return res, e.Store.Approve(id, data)
}

// check는 비용이 드는 실행을 시작하기 전에 필요한 것이 있는지 본다.
func (e Env) check() error {
	for name, args := range map[string][]string{"worker": e.Config.Worker, "resume": e.Config.Resume, "reviewer": e.Config.Reviewer} {
		if len(args) == 0 {
			continue
		}
		if _, err := exec.LookPath(args[0]); err != nil {
			return fmt.Errorf("%s를 실행할 수 없습니다. 설치하거나 %s의 %s를 바꾸세요: %w", name, config.File, name, err)
		}
	}
	return e.Repo.CheckIdentity()
}

func (e Env) last(id string) (Result, error) {
	st, err := e.Store.Get(id)
	if err != nil {
		return Result{}, err
	}
	if st.Stage == store.Working {
		return Result{}, fmt.Errorf("%s는 진행 중입니다. 'orio watch'로 끝나기를 기다리세요. 버리려면 'orio clean %s --force'로 지우세요", id, id)
	}
	var res Result
	if err := json.Unmarshal(st.Result, &res); err != nil {
		return Result{}, fmt.Errorf("%s의 저장된 결과를 읽을 수 없습니다: %w", id, err)
	}
	return res, nil
}

// loop는 구현, 확인, 리뷰를 되풀이한다. prev는 지난번에 판정한 커밋이다.
func (e Env) loop(ctx context.Context, t task.Task, base, prev string) (Result, error) {
	res := e.blank(t, base, prev)
	for {
		next, back, err := e.round(ctx, t, base, prev)
		if err != nil {
			// 중단되어도 사람이 reject로 이어 갈 수 있게 남긴다.
			res.Status, res.Reason = AgentFailed, "중단됨: "+err.Error()
			return Result{}, errors.Join(err, e.finish(res))
		}
		res = next
		if back == nil {
			return res, e.finish(res)
		}
		e.Progress(fmt.Sprintf("%s → 다시 맡깁니다 (%d/%d)", res.Reason, res.Rounds+1, MaxRounds))
		if err := e.Store.SendBack(t.ID, *back); err != nil {
			return Result{}, err
		}
		prev = res.Commit
	}
}

// blank는 아직 판정하지 않은 결과다.
func (e Env) blank(t task.Task, base, commit string) Result {
	return Result{Task: t.ID, Title: t.Title, Branch: repo.Branch(t.ID), Worktree: e.Repo.Worktree(t.ID), Base: base, Commit: commit}
}

func (e Env) finish(res Result) error {
	stage := store.Failed
	switch res.Status {
	case Passed:
		stage = store.Approved
	case NeedsHuman:
		stage = store.Waiting
	}
	data, err := json.Marshal(res)
	if err != nil {
		return err
	}
	return e.Store.Finish(res.Task, stage, data)
}

// round는 한 바퀴를 돈다. 되돌려 보내야 하면 보낼 메일을 함께 돌려준다.
func (e Env) round(ctx context.Context, t task.Task, base, prev string) (Result, *store.Message, error) {
	n, err := e.Store.Attempt(t.ID)
	if err != nil {
		return Result{}, nil, err
	}
	st, err := e.Store.Get(t.ID)
	if err != nil {
		return Result{}, nil, err
	}
	mail, err := e.Store.Pending(t.ID)
	if err != nil {
		return Result{}, nil, err
	}
	logs := filepath.Join(e.Repo.LogDir(t.ID), strconv.Itoa(n))
	if err := os.MkdirAll(logs, 0o755); err != nil {
		return Result{}, nil, err
	}

	args, text := e.Config.Worker, prompt(t)
	if len(mail) > 0 {
		if len(e.Config.Resume) > 0 {
			args, text = e.Config.Resume, feedback(mail, t)
		} else {
			text += "\n" + feedback(mail, t)
		}
	}
	if err := e.Store.SetPhase(t.ID, store.Implementing); err != nil {
		return Result{}, nil, err
	}
	e.Progress(fmt.Sprintf("구현: %s", args[0]))
	res, err := e.attempt(ctx, t, base, logs, fill(args, "{session}", st.Session), text)
	if err != nil {
		return Result{}, nil, err
	}
	res.Rounds = st.Rounds
	if err := e.Store.Delivered(mail); err != nil {
		return Result{}, nil, err
	}
	canFix := st.Rounds < MaxRounds

	if res.Status == VerifyFailed && canFix {
		body := fmt.Sprintf("판정 명령이 실패했습니다: %s\n\n출력 마지막 부분:\n%s", t.Verify, Tail(res.Log, 60))
		return res, &store.Message{From: fromVerify, Body: body}, nil
	}
	if res.Status != Passed {
		return res, nil, nil
	}
	if res.Commit == prev && answered(mail) {
		res.Status = NeedsHuman
		res.Reason = "에이전트가 지적을 받고도 아무것도 바꾸지 않았습니다. 로그에서 이유를 확인하세요"
		res.Log = filepath.Join(logs, "agent.log")
		return res, nil, nil
	}

	verdict, why, err := e.review(ctx, t, res, logs)
	if err != nil {
		return Result{}, nil, err
	}
	res.Review = verdict
	changes, err := repo.Changes(res.Worktree, base, res.Commit)
	if err != nil {
		return Result{}, nil, err
	}
	action, reason := gate.Decide(gate.Input{
		HumanOnly: t.Human, Changes: changes, Risky: e.Config.Risky,
		Verdict: verdict, NoVerdict: why, CanFix: canFix,
	})
	res.Reason = reason
	switch action {
	case gate.Pass:
		return res, nil, nil
	case gate.Fix:
		return res, &store.Message{From: fromReviewer, Body: review.Mail(verdict.Findings)}, nil
	}
	res.Status = NeedsHuman
	return res, nil, nil
}

// answered는 사람이나 리뷰어의 의견이 있었는지 본다. verify 실패는 다시 실행해 확인하면 된다.
func answered(mail []store.Message) bool {
	for _, m := range mail {
		if m.From != fromVerify {
			return true
		}
	}
	return false
}

// review는 일회용 worktree에서 리뷰어를 새로 실행한다. 리뷰하지 못했으면 그 이유를 돌려준다.
func (e Env) review(ctx context.Context, t task.Task, res Result, logs string) (*review.Verdict, string, error) {
	if len(e.Config.Reviewer) == 0 {
		return nil, "설정에서 리뷰어를 껐습니다", nil
	}
	diff, err := repo.Diff(res.Worktree, res.Base, res.Commit)
	if err != nil {
		return nil, "", err
	}
	if len(diff) > maxDiff {
		return nil, fmt.Sprintf("변경이 너무 큽니다 (%dKB). 작업을 더 작게 나누세요", len(diff)/1000), nil
	}
	schema, out := filepath.Join(logs, "schema.json"), filepath.Join(logs, "review.json")
	text := review.Prompt(t, diff)
	if err := os.WriteFile(schema, review.Schema, 0o644); err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(filepath.Join(logs, "review-prompt.md"), []byte(text), 0o644); err != nil {
		return nil, "", err
	}
	dir, remove, err := e.Repo.Snapshot(t.ID, res.Commit)
	if err != nil {
		return nil, "", err
	}
	if err := e.Store.SetPhase(t.ID, store.Reviewing); err != nil {
		return nil, "", errors.Join(err, remove())
	}
	e.Progress(fmt.Sprintf("리뷰: %s", e.Config.Reviewer[0]))
	timeout := e.timeout(t)
	runErr := step(ctx, e.Runner, timeout, proc.Cmd{
		Dir: dir, Args: fill(e.Config.Reviewer, "{schema}", schema, "{prompt}", text),
		Log: filepath.Join(logs, "review.log"), Out: out, Lock: e.lock,
	})
	if err := remove(); err != nil {
		return nil, "", err
	}
	var exit *exec.ExitError
	switch {
	case errors.Is(runErr, context.DeadlineExceeded):
		return nil, fmt.Sprintf("리뷰어가 %s 안에 끝나지 않았습니다", timeout), nil
	case errors.As(runErr, &exit):
		return nil, fmt.Sprintf("리뷰어가 오류로 끝났습니다 (%s)", exit), nil
	case runErr != nil:
		return nil, "", runErr
	}
	// 리뷰어도 같은 저장소를 쓰므로 판정한 커밋이 그대로인지 확인한다.
	if head, err := repo.Head(res.Worktree); err != nil {
		return nil, "", err
	} else if head != res.Commit {
		return nil, "리뷰하는 동안 작업 브랜치가 바뀌었습니다", nil
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, "", err
	}
	v, err := review.Parse(data)
	if err != nil {
		return nil, err.Error(), nil
	}
	return &v, "", nil
}

func (e Env) timeout(t task.Task) time.Duration {
	if t.Timeout > 0 {
		return t.Timeout
	}
	return e.Config.Timeout
}

// fill은 자리표시자를 한 번만 바꾼다. 바꾼 내용 안의 자리표시자는 건드리지 않는다.
func fill(args []string, oldnew ...string) []string {
	r := strings.NewReplacer(oldnew...)
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = r.Replace(a)
	}
	return out
}

func feedback(mail []store.Message, t task.Task) string {
	title := map[string]string{fromReviewer: "다른 에이전트의 리뷰", fromVerify: "판정 결과", fromHuman: "사람의 의견"}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: 고칠 내용\n", t.ID)
	for _, m := range mail {
		fmt.Fprintf(&b, "\n## %s\n%s\n", title[m.From], strings.TrimSpace(m.Body))
	}
	fmt.Fprintf(&b, `
지적이 실제로 맞는지 코드로 먼저 확인하세요. 맞으면 고치고, 고친 동작을 확인하는 테스트를 추가하세요.
틀린 지적이면 코드를 바꾸지 말고 이유를 적으세요. 처음 작업의 규칙은 그대로 지키세요.

끝나면 다음 명령으로 다시 판정합니다.

    %s
`, t.Verify)
	return b.String()
}

// Tail은 로그의 마지막 n줄이다. 읽을 수 없으면 비어 있다.
func Tail(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
