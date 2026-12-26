//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hiidy/agentorio/internal/run"
)

func setup(t *testing.T, agent string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "test")
		t.Setenv("GIT_"+who+"_EMAIL", "test@example.com")
	}
	dir := t.TempDir()
	worker, _ := json.Marshal(map[string]any{"worker": []string{"sh", "-c", agent}})
	cmd := exec.Command("sh", "-c", `git init -q -b main && mkdir tasks &&
		printf '# T1: 제목\nverify: grep -q two a.txt\n\n본문\n' > tasks/T1.md &&
		cat > agentorio.json && echo one > a.txt && git add . && git commit -qm init`)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(worker)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return dir
}

func exec1(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli(t.Context(), dir, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRunAndClean(t *testing.T) {
	dir := setup(t, "echo two > a.txt")
	code, out, _ := exec1(t, dir, "run", "T1", "--json")
	var res run.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if code != 0 || res.Status != run.Passed || res.Commit == "" {
		t.Fatalf("code=%d res=%+v", code, res)
	}
	if code, _, msg := exec1(t, dir, "run", "T1"); code != 1 || !strings.Contains(msg, "orio clean T1") {
		t.Errorf("다시 실행: code=%d %s", code, msg)
	}
	if code, _, msg := exec1(t, dir, "clean", "T1"); code != 1 || !strings.Contains(msg, "--force") {
		t.Errorf("clean: code=%d %s", code, msg)
	}
	if code, _, msg := exec1(t, dir, "clean", "--force", "T1"); code != 0 {
		t.Errorf("clean --force: code=%d %s", code, msg)
	}
}

func TestFailureReport(t *testing.T) {
	dir := setup(t, "echo 완료했습니다")
	code, out, _ := exec1(t, dir, "run", "T1")
	if code != 4 || !strings.Contains(out, "바뀐 파일이 없습니다") || !strings.Contains(out, "완료했습니다") {
		t.Errorf("code=%d\n%s", code, out)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"nope"}, {"run"}, {"run", "T1", "T2"}, {"run", "T1", "--force"}} {
		if code, _, _ := exec1(t, t.TempDir(), args...); code != 2 {
			t.Errorf("%v: code = %d, want 2", args, code)
		}
	}
}

// 새 Status를 추가하고 종료 코드를 빠뜨리면 여기서 드러난다.
func TestExitCodesAreDistinct(t *testing.T) {
	seen := map[int]run.Status{}
	for _, s := range []run.Status{run.Passed, run.AgentFailed, run.NoChange, run.VerifyFailed, run.TimedOut, run.Violation} {
		code, ok := exitCodes[s]
		if prev, dup := seen[code]; !ok || dup {
			t.Errorf("%s: code=%d ok=%v, %s와 겹침", s, code, ok, prev)
		}
		seen[code] = s
	}
}
