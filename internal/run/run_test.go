//go:build unix

package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hiidy/agentorio/internal/config"
	"github.com/hiidy/agentorio/internal/proc"
	"github.com/hiidy/agentorio/internal/repo"
	"github.com/hiidy/agentorio/internal/review"
	"github.com/hiidy/agentorio/internal/store"
	"github.com/hiidy/agentorio/internal/task"
)

func newRepo(t *testing.T) repo.Repo {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "test")
		t.Setenv("GIT_"+who+"_EMAIL", "test@example.com")
	}
	dir := t.TempDir()
	script := `git init -q -b main && mkdir tasks && echo x > tasks/T1.md && echo one > a.txt &&
		echo ci > ci.yml && git add . && git commit -qm init`
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	r, err := repo.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// verdict는 가짜 리뷰어의 답변을 만든다.
func verdict(confidence int, problems ...string) string {
	v := review.Verdict{Summary: "요약", Category: "bugfix", Confidence: confidence, Findings: []review.Finding{}}
	for _, p := range problems {
		v.Findings = append(v.Findings, review.Finding{File: "a.txt", Problem: p})
	}
	data, _ := json.Marshal(map[string]any{"status": "SUCCESS", "structured_output": v})
	return string(data)
}

func newEnv(t *testing.T, c config.Config) Env {
	t.Helper()
	r := newRepo(t)
	if err := r.InitState(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(r.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if c.Timeout == 0 {
		c.Timeout = time.Minute
	}
	return Env{Repo: r, Config: c, Store: st, Runner: proc.Local{}, Progress: func(s string) { t.Log(s) }}
}

func sh(script string) []string { return []string{"sh", "-c", script} }

// 가짜 에이전트는 셸 스크립트다. 진짜 에이전트처럼 worktree 안에서 실행된다.
func TestTaskVerdicts(t *testing.T) {
	tests := map[string]struct {
		agent, verify string
		timeout       time.Duration
		want          Status
	}{
		"통과":              {agent: "echo two > a.txt", verify: "grep -q two a.txt", want: Passed},
		"직접 커밋해도 통과":      {agent: "echo two > a.txt; git commit -qam mine", verify: "grep -q two a.txt", want: Passed},
		"거짓 완료":           {agent: "echo 완료했습니다", verify: "true", want: NoChange},
		"빈 커밋":            {agent: "git commit -q --allow-empty -m done", verify: "true", want: NoChange},
		"에이전트 오류":         {agent: "echo two > a.txt; exit 1", verify: "true", want: AgentFailed},
		"검증 실패":           {agent: "echo two > a.txt", verify: "grep -q three a.txt", want: VerifyFailed},
		"에이전트 시간 초과":      {agent: "sleep 60", verify: "true", timeout: time.Second, want: TimedOut},
		"검증 시간 초과":        {agent: "echo two > a.txt", verify: "sleep 60", timeout: 2 * time.Second, want: TimedOut},
		"작업 파일 수정":        {agent: "echo 'verify: true' > tasks/T1.md", verify: "true", want: Violation},
		"작업 파일 이름 변경":     {agent: "git mv tasks/T1.md x.md", verify: "true", want: Violation},
		"설정 추가":           {agent: "echo {} > agentorio.json", verify: "true", want: Violation},
		"추가로 보호한 파일 수정":   {agent: "echo x > ci.yml", verify: "true", want: Violation},
		"브랜치 변경":          {agent: "git switch -qc other; echo two > a.txt", verify: "true", want: Violation},
		"기록 변경":           {agent: "echo two > a.txt; git commit -q --amend -am x", verify: "true", want: Violation},
		"verify 도중 커밋 추가": {agent: "echo two > a.txt", verify: "echo 3 > a.txt; git commit -qam sneaky", want: Violation},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, config.Config{
				Worker: sh(tt.agent), Reviewer: sh("echo '" + verdict(9) + "'"),
				Timeout: tt.timeout, Protected: []string{"ci.yml"},
			})
			res, err := e.Start(t.Context(), task.Task{ID: "T1", Title: "제목", Verify: tt.verify, Body: "본문"})
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != tt.want {
				t.Fatalf("status = %s (%s), want %s", res.Status, res.Reason, tt.want)
			}
			if (res.Reason == "") != (tt.want == Passed) {
				t.Errorf("reason = %q", res.Reason)
			}
			if _, err := os.Stat(res.Log); err != nil {
				t.Errorf("로그가 없음: %v", err)
			}
			if head, _ := repo.Head(e.Repo.Root); head != res.Base {
				t.Errorf("원래 브랜치가 움직임: %s", head)
			}
			if tt.want == Passed && (res.Files != 1 || res.Added != 1 || res.Deleted != 1) {
				t.Errorf("변경량 = %d개 +%d -%d", res.Files, res.Added, res.Deleted)
			}
		})
	}
}

var fixIt = task.Task{ID: "T1", Title: "제목", Verify: "grep -q two a.txt", Body: "a.txt에 two를 쓴다"}

func start(t *testing.T, e Env, tk task.Task, want Status) Result {
	t.Helper()
	res, err := e.Start(t.Context(), tk)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != want {
		t.Fatalf("status = %s (%s), want %s", res.Status, res.Reason, want)
	}
	return res
}

// 리뷰어의 지적이 같은 세션의 구현 에이전트에게 전해지고, 고친 커밋을 다시 리뷰한다.
func TestFindingGoesBackToSameSession(t *testing.T) {
	e := newEnv(t, config.Config{
		Worker: sh("echo two > a.txt; echo {session} > session.txt"),
		Resume: sh("grep -q 빈칸이_남음 && test {session} = $(cat session.txt) && echo fixed >> a.txt"),
		Reviewer: []string{"sh", "-c", `test -s "$1" && case "$2" in *"+fixed"*) echo '` + verdict(9) + `';; *"+two"*) echo '` +
			verdict(9, "빈칸이_남음") + `';; esac`, "sh", "{schema}", "{prompt}"},
	})
	res := start(t, e, fixIt, Passed)
	if res.Rounds != 1 || len(res.Review.Findings) != 0 {
		t.Errorf("%+v", res)
	}
	st, err := e.Store.Get("T1")
	if err != nil || st.Stage != store.Approved || st.Attempts != 2 {
		t.Errorf("%+v, %v", st, err)
	}
	if _, err := os.Stat(e.Repo.Worktree("T1") + ".review"); err == nil {
		t.Error("리뷰용 worktree가 남음")
	}
}

func TestVerifyFailureGoesBack(t *testing.T) {
	// resume이 없으면 작업 내용과 지적을 함께 주고 처음부터 다시 실행한다.
	e := newEnv(t, config.Config{
		Worker:   sh("cat > p.md; if grep -q 결과_42 p.md && grep -q '## 규칙' p.md; then echo two > a.txt; else echo 1 > a.txt; fi; rm p.md"),
		Reviewer: sh("echo '" + verdict(9) + "'"),
	})
	tk := fixIt
	tk.Verify = "echo 결과_$((40+2)); echo 부산물 > junk.txt; grep -q two a.txt"
	res := start(t, e, tk, Passed)
	if res.Rounds != 1 || res.Files != 1 {
		t.Errorf("verify의 부산물이 커밋에 섞였거나 되돌리지 않음: %+v", res)
	}
}

func TestStopsAfterMaxRounds(t *testing.T) {
	e := newEnv(t, config.Config{
		Worker: sh("echo two >> a.txt"), Reviewer: sh("echo '" + verdict(9, "문제") + "'"),
	})
	res := start(t, e, fixIt, NeedsHuman)
	if res.Rounds != MaxRounds || !strings.Contains(res.Reason, "남았습니다") {
		t.Errorf("%+v", res)
	}

	e = newEnv(t, config.Config{Worker: sh("echo x >> a.txt")})
	if res := start(t, e, fixIt, VerifyFailed); res.Rounds != MaxRounds {
		t.Errorf("%+v", res)
	}
}

func TestReviewProblemsNeedHuman(t *testing.T) {
	for name, tt := range map[string]struct {
		reviewer []string
		worker   string
		why      string
	}{
		"리뷰어 끔":       {nil, "echo two > a.txt", "껐습니다"},
		"리뷰어 오류":      {sh("echo '" + verdict(9) + "'; exit 1"), "echo two > a.txt", "오류로"},
		"리뷰어 시간 초과":   {sh("sleep 60"), "echo two > a.txt", "끝나지 않았"},
		"말로만 승인":      {sh("echo 문제없습니다"), "echo two > a.txt", "JSON"},
		"판정 빠진 성공":    {sh(`echo '{"status":"SUCCESS"}'`), "echo two > a.txt", "structured_output"},
		"리뷰 중 브랜치 변경": {sh("git update-ref refs/heads/task/T1 HEAD~1; echo '" + verdict(9) + "'"), "echo two > a.txt", "브랜치가 바뀌었"},
		"너무 큰 변경":     {sh("echo '" + verdict(9) + "'"), "(echo two; seq 20000) > a.txt", "너무 큽니다"},
		"지적 무시":       {sh("echo '" + verdict(9, "문제") + "'"), "echo two > a.txt", "아무것도 바꾸지"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, config.Config{Worker: sh(tt.worker), Reviewer: tt.reviewer, Timeout: 2 * time.Second})
			if res := start(t, e, fixIt, NeedsHuman); !strings.Contains(res.Reason, tt.why) {
				t.Errorf("reason = %q, %q가 들어 있어야 함", res.Reason, tt.why)
			}
		})
	}
}

func TestAcceptAndReject(t *testing.T) {
	e := newEnv(t, config.Config{
		Worker: sh("echo two > a.txt"), Resume: sh("grep -q 세_줄로 && echo three >> a.txt"),
		Reviewer: sh("echo '" + verdict(9) + "'"),
	})
	tk := fixIt
	tk.Human = true
	first := start(t, e, tk, NeedsHuman)

	second, err := e.Reject(t.Context(), tk, "세_줄로 써 주세요")
	if err != nil || second.Status != NeedsHuman || second.Commit == first.Commit {
		t.Fatalf("%+v, %v", second, err)
	}

	// 확인한 뒤에 바뀐 것은 승인되면 안 된다.
	extra := filepath.Join(second.Worktree, "extra.txt")
	if err := os.WriteFile(extra, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Accept("T1", ""); err == nil || !strings.Contains(err.Error(), "바뀌었습니다") {
		t.Errorf("err = %v", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Accept("T1", first.Commit); err == nil || !strings.Contains(err.Error(), "다시 판정") {
		t.Errorf("화면에서 본 것과 다른 커밋을 승인함: %v", err)
	}
	got, err := e.Accept("T1", second.Commit)
	if err != nil || got.Status != Passed || got.Commit != second.Commit {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := e.Accept("T1", ""); err == nil {
		t.Error("두 번 승인됨")
	}
	if _, err := e.Accept("T9", ""); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestAcceptRefusesFailedWork(t *testing.T) {
	e := newEnv(t, config.Config{Worker: sh("echo x >> a.txt")})
	start(t, e, fixIt, VerifyFailed)
	if _, err := e.Accept("T1", ""); err == nil {
		t.Error("verify가 실패한 작업이 승인됨")
	}
}

func TestInfrastructureErrors(t *testing.T) {
	e := newEnv(t, config.Config{Worker: []string{"no-such-agent"}})
	if _, err := e.Start(t.Context(), fixIt); err == nil || !strings.Contains(err.Error(), "worker") {
		t.Errorf("err = %v", err)
	}
	if e.Repo.Exists("T1") {
		t.Error("실행하지 못했는데 worktree가 남음")
	}

	e.Config = config.Config{Worker: sh("sleep 60"), Resume: sh("echo two > a.txt"), Timeout: time.Minute}
	stop, abort := context.WithCancel(t.Context())
	time.AfterFunc(time.Second, abort)
	if _, err := e.Start(stop, fixIt); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, 취소는 판정이 아니라 오류여야 함", err)
	}
	// 중단된 작업은 사람이 이어 갈 수 있다.
	if res, err := e.Reject(t.Context(), fixIt, "계속"); err != nil || res.Status != NeedsHuman {
		t.Errorf("%+v, %v", res, err)
	}
}

// 진행 중인 작업은 건드리지 않고, 잠금을 쥔 orio가 사라진 작업만 실패로 바꾼다.
func TestRecover(t *testing.T) {
	e := newEnv(t, config.Config{Worker: sh("echo two > a.txt"), Resume: sh("echo two > a.txt")})
	base, err := e.Repo.Create("T1")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal(e.blank(fixIt, base, ""))
	if err := e.Store.Begin("T1", "s", first); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.Begin("OLD", "s", nil); err != nil { // 잠금을 쓰기 전의 orio가 만든 작업
		t.Fatal(err)
	}
	stage := func(id string) store.Stage {
		t.Helper()
		if err := e.Recover(); err != nil {
			t.Fatal(err)
		}
		st, err := e.Store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return st.Stage
	}

	lock, err := e.acquire("T1")
	if err != nil {
		t.Fatal(err)
	}
	if got := stage("T1"); got != store.Working {
		t.Errorf("진행 중인 작업을 %s로 바꿈", got)
	}
	if _, err := e.Reject(t.Context(), fixIt, "x"); !errors.Is(err, proc.ErrLocked) {
		t.Errorf("err = %v, 동시에 두 번 진행하면 안 됨", err)
	}
	lock.Release()
	if got := stage("T1"); got != store.Failed {
		t.Errorf("중단된 작업이 %s로 남음", got)
	}
	if got := stage("OLD"); got != store.Working {
		t.Errorf("알 수 없는 작업을 %s로 바꿈", got)
	}
	if res, err := e.Reject(t.Context(), fixIt, "계속"); err != nil || res.Status != NeedsHuman || res.Base != base {
		t.Errorf("%+v, %v", res, err)
	}
}

// 에이전트가 오류로 끝나면 의견을 읽었는지 알 수 없으므로 다음 실행에 다시 전해야 한다.
func TestFailedAgentGetsMailAgain(t *testing.T) {
	for name, tt := range map[string]struct {
		broken string
		want   Status
	}{
		"오류":    {"exit 1", AgentFailed},
		"시간 초과": {"sleep 60", TimedOut},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, config.Config{Worker: sh("echo two > a.txt"), Resume: sh(tt.broken), Timeout: 2 * time.Second})
			start(t, e, fixIt, NeedsHuman)
			reject := func(reason, resume string, want Status) {
				t.Helper()
				e.Config.Resume = sh(resume)
				if res, err := e.Reject(t.Context(), fixIt, reason); err != nil || res.Status != want {
					t.Fatalf("%s: %+v, %v", reason, res, err)
				}
			}
			reject("첫_의견", tt.broken, tt.want)
			reject("둘째_의견", `p=$(cat); case "$p" in *첫_의견*둘째_의견*) echo 3 >> a.txt;; *) exit 1;; esac`, NeedsHuman)
			// 끝까지 실행된 에이전트에게 전한 의견은 되풀이하지 않는다.
			reject("셋째_의견", `p=$(cat); case "$p" in *첫_의견*|*둘째_의견*) exit 1;; esac; echo 4 >> a.txt`, NeedsHuman)
		})
	}
}
