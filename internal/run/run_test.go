//go:build unix

package run

import (
	"context"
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
			r := newRepo(t)
			if tt.timeout == 0 {
				tt.timeout = time.Minute
			}
			c := config.Config{Worker: []string{"sh", "-c", tt.agent}, Timeout: tt.timeout, Protected: []string{"ci.yml"}}
			res, err := Task(t.Context(), r, c, task.Task{ID: "T1", Title: "제목", Verify: tt.verify, Body: "본문"}, proc.Local{})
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
			if head, _ := repo.Head(r.Root); head != res.Base {
				t.Errorf("원래 브랜치가 움직임: %s", head)
			}
			if tt.want == Passed && (res.Files != 1 || res.Added != 1 || res.Deleted != 1) {
				t.Errorf("변경량 = %d개 +%d -%d", res.Files, res.Added, res.Deleted)
			}
		})
	}
}

func TestPromptReachesAgent(t *testing.T) {
	r := newRepo(t)
	c := config.Config{Worker: []string{"sh", "-c", "cat > got.md"}, Timeout: time.Minute}
	tk := task.Task{ID: "T1", Title: "제목", Verify: "go test ./x", Body: "401을 반환한다"}
	tk.Verify = "test -s got.md"
	res, err := Task(t.Context(), r, c, tk, proc.Local{})
	if err != nil || res.Status != Passed {
		t.Fatalf("%+v, %v", res, err)
	}
	got, err := os.ReadFile(filepath.Join(res.Worktree, "got.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"T1: 제목", tk.Body, tk.Verify} {
		if !strings.Contains(string(got), want) {
			t.Errorf("프롬프트에 %q가 없음", want)
		}
	}
}

func TestInfrastructureErrors(t *testing.T) {
	r := newRepo(t)
	tk := task.Task{ID: "T1", Title: "제목", Verify: "true", Body: "본문"}
	c := config.Config{Worker: []string{"no-such-agent"}, Timeout: time.Minute}
	if _, err := Task(t.Context(), r, c, tk, proc.Local{}); err == nil || !strings.Contains(err.Error(), "worker") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(r.Worktree("T1")); err == nil {
		t.Error("실행하지 못했는데 worktree가 남음")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c.Worker = []string{"sh", "-c", "sleep 60"}
	if _, err := Task(ctx, r, c, tk, proc.Local{}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, 취소는 판정이 아니라 오류여야 함", err)
	}
}
