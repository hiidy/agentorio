//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hiidy/agentorio/internal/run"
	"github.com/hiidy/agentorio/internal/store"
)

// 테스트 파일이 스스로를 orio로 실행할 수 있게 한다. review의 반려와 강제 종료를 실제 프로세스로 확인한다.
func TestMain(m *testing.M) {
	if os.Getenv("ORIO_TEST_AS_CLI") != "" {
		main()
	}
	os.Setenv("ORIO_TEST_AS_CLI", "1") // 이 프로세스가 띄우는 것은 모두 orio로 동작한다
	os.Exit(m.Run())
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 200 {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("10초 안에 되지 않음: %s", what)
}

func TestReviewAccept(t *testing.T) {
	dir := setup(t, "echo two > a.txt; echo x > b.txt")
	exec1(t, dir, "run", "T1")
	code, out, msg := typed(t, dir, "d\nx\nㅁ\n", "review")
	if code != 0 || !strings.Contains(out, "1/1") || !strings.Contains(out, "+two") ||
		!strings.Contains(out, "글자 하나를") || !strings.Contains(out, "승인했습니다") || !strings.Contains(out, "검수 1") {
		t.Fatalf("code=%d\n%s%s", code, out, msg)
	}
	// 승인한 뒤에는 검수할 작업으로 다시 나오고, 합치면 사라진다.
	if _, out, _ := typed(t, dir, "a\ns\n", "review"); !strings.Contains(out, "git merge") || !strings.Contains(out, "승인을 기다리는 작업이 아닙니다") {
		t.Errorf("%s", out)
	}
	merge := exec.Command("git", "merge", "-q", "task/T1")
	merge.Dir = dir
	if out, err := merge.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if _, out, _ := exec1(t, dir, "review"); !strings.Contains(out, "합침 1") || strings.Contains(out, "1/1") {
		t.Errorf("%s", out)
	}
}

// 입력이 줄바꿈 없이 끊기면 승인하지 않는다.
func TestReviewIgnoresCutOffInput(t *testing.T) {
	dir := setup(t, "echo two > a.txt; echo x > b.txt")
	exec1(t, dir, "run", "T1")
	if code, out, _ := typed(t, dir, "a", "review"); code != 0 || strings.Contains(out, "승인했습니다") {
		t.Errorf("code=%d\n%s", code, out)
	}
}

func TestReviewRejectRunsInBackground(t *testing.T) {
	// 반려 의견을 받으면 go 파일이 생길 때까지 끝나지 않는다.
	dir := setup(t, `p=$(cat); echo two > a.txt; echo x >> b.txt
		case "$p" in *"-이름을 바꿔"*) while ! test -e ../../../go; do sleep 0.05; done;; esac`)
	exec1(t, dir, "run", "T1")
	code, out, msg := typed(t, dir, "r\n\nr\n-이름을 바꿔 주세요\n", "review")
	if code != 0 || !strings.Contains(out, "다시 맡겼습니다") || !strings.Contains(out, "진행 중 1") {
		t.Fatalf("code=%d\n%s%s", code, out, msg)
	}
	if code, _, msg := exec1(t, dir, "clean", "T1"); code != 1 || !strings.Contains(msg, "진행 중") {
		t.Errorf("code=%d %s", code, msg)
	}
	if err := os.WriteFile(filepath.Join(dir, "go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, "다시 판정", func() bool {
		_, out, _ := exec1(t, dir, "inbox")
		return strings.Contains(out, "확인 1")
	})
}

func TestReviewReportsFailedReject(t *testing.T) {
	dir := setup(t, "echo two > a.txt; echo x > b.txt")
	exec1(t, dir, "run", "T1")
	if err := os.WriteFile(filepath.Join(dir, "agentorio.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := typed(t, dir, "r\n고쳐 주세요\nq\n", "review"); !strings.Contains(out, "다시 맡기지 못했습니다") || !strings.Contains(out, "agentorio.json") {
		t.Errorf("%s", out)
	}
}

// orio가 강제로 종료되면 에이전트가 끝날 때까지 기다렸다가 중단된 작업으로 보여 준다.
func TestKilledRun(t *testing.T) {
	dir := setup(t, "echo two > a.txt; echo $$ > ../../pid; exec sleep 60")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	orio := exec.Command(exe, "run", "T1")
	orio.Dir = dir
	if err := orio.Start(); err != nil {
		t.Fatal(err)
	}
	agent := 0
	eventually(t, "에이전트 시작", func() bool {
		data, _ := os.ReadFile(filepath.Join(dir, ".agentorio", "pid"))
		agent, _ = strconv.Atoi(strings.TrimSpace(string(data)))
		return agent > 0
	})
	t.Cleanup(func() { syscall.Kill(agent, syscall.SIGKILL) })
	orio.Process.Kill()
	orio.Wait()
	if _, out, _ := exec1(t, dir, "inbox"); !strings.Contains(out, "진행 중 1") || !strings.Contains(out, "구현 중") || !strings.Contains(out, "제목") {
		t.Errorf("에이전트가 아직 일하는데 진행 중이 아님:\n%s", out)
	}
	if err := syscall.Kill(agent, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, "중단 감지", func() bool {
		_, out, _ := exec1(t, dir, "inbox")
		return strings.Contains(out, "막힘 1") && strings.Contains(out, "갑자기 종료")
	})
}

func TestWatchStops(t *testing.T) {
	dir := setup(t, "echo two > a.txt")
	exec1(t, dir, "run", "T1")
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	if code := cli(ctx, dir, []string{"watch"}, strings.NewReader(""), &out, &out); code != 0 {
		t.Errorf("code = %d", code)
	}
	if s := out.String(); !strings.Contains(s, "검수 1") || strings.Contains(s, "\x1b") {
		t.Errorf("%q", s)
	}
}

func TestStatuses(t *testing.T) {
	mk := func(g group, id string, seen bool) item {
		return item{Task: store.Task{ID: id, Seen: seen}, group: g, res: run.Result{Reason: "이유"}}
	}
	for name, tt := range map[string]struct {
		items []item
		want  string
	}{
		"없음":            {nil, ""},
		"진행 중":          {[]item{mk(running, "T1", false)}, "batch=working"},
		"확인과 진행 중":      {[]item{mk(toDecide, "T1", false), mk(running, "T2", false)}, "need=blocked batch=working"},
		"막힘도 알림":        {[]item{mk(stuck, "T1", false), mk(running, "T2", false)}, "need=blocked batch=working"},
		"하나가 사람을 기다림":   {[]item{mk(toDecide, "T1", false)}, "need=blocked"},
		"하나가 통과":        {[]item{mk(toMerge, "T1", false)}, "batch=done"},
		"여럿이 모두 끝남":     {[]item{mk(toDecide, "T1", false), mk(toMerge, "T2", false)}, "need=blocked batch=done"},
		"이미 봄":          {[]item{mk(toDecide, "T1", true), mk(toMerge, "T2", true)}, ""},
		"본 뒤에 새로 생김":    {[]item{mk(toDecide, "T1", true), mk(stuck, "T2", false)}, "need=blocked"},
		"합친 작업은 알리지 않음": {[]item{mk(merged, "T1", false)}, ""},
	} {
		var b board
		for _, it := range tt.items {
			b[it.group] = append(b[it.group], it)
		}
		var got []string
		for _, s := range statuses(b) {
			got = append(got, s.id+"="+s.state)
		}
		if s := strings.Join(got, " "); s != tt.want {
			t.Errorf("%s: %q, want %q", name, s, tt.want)
		}
	}
}

func TestReporter(t *testing.T) {
	var r reporter
	msg := "b\x1b]0;x\x07.txt\n바뀜"
	first := r.update([]status{{"need", "blocked", "T1 확인", msg}, {"batch", "working", "작업", "2개"}})
	want := base64.StdEncoding.EncodeToString([]byte("b ]0;x .txt 바뀜"))
	if !strings.Contains(first, "\x1b]7501;state=blocked:kind=question:app=orio:id=need:") || !strings.Contains(first, ":msg="+want+"\x1b\\") {
		t.Errorf("%q", first)
	}
	// 기다리는 작업이 늘어도 다시 알리지 않고, 진행 중인 개수만 바꾼다.
	if s := r.update([]status{{"need", "blocked", "T2 확인", "y"}, {"batch", "working", "작업", "1개"}}); strings.Contains(s, "need") || !strings.Contains(s, "id=batch") {
		t.Errorf("%q", s)
	}
	if s := r.update(nil); strings.Count(s, "state=clear") != 2 {
		t.Errorf("%q", s)
	}
	if s := r.update([]status{{"need", "blocked", "T3 확인", "z"}}); !strings.Contains(s, "state=blocked") {
		t.Errorf("본 뒤에 새로 생긴 일을 알리지 않음: %q", s)
	}
	if s := encode(strings.Repeat("가", 500), 200); len(s) > 2732 {
		t.Errorf("msg가 %d바이트라 터미널이 버림", len(s))
	}
}
