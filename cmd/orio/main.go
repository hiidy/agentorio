// orio는 작업 하나를 AI 에이전트에게 맡기고 결과를 직접 검증한다.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/hiidy/agentorio/internal/config"
	"github.com/hiidy/agentorio/internal/proc"
	"github.com/hiidy/agentorio/internal/repo"
	"github.com/hiidy/agentorio/internal/run"
	"github.com/hiidy/agentorio/internal/task"
)

const usage = `사용법:
  orio run <ID> [--json]     tasks/<ID>.md를 에이전트에게 맡기고 판정한다
  orio clean <ID> [--force]  작업의 worktree와 브랜치를 지운다

종료 코드:
  0 통과   1 실행 오류   2 잘못된 사용법
  3 에이전트 오류   4 변경 없음   5 verify 실패   6 시간 초과   7 규칙 위반
`

var exitCodes = map[run.Status]int{
	run.Passed: 0, run.AgentFailed: 3, run.NoChange: 4,
	run.VerifyFailed: 5, run.TimedOut: 6, run.Violation: 7,
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli(ctx, ".", os.Args[1:], os.Stdout, os.Stderr))
}

func cli(ctx context.Context, dir string, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	var asJSON, force bool
	switch args[0] {
	case "run":
		flags.BoolVar(&asJSON, "json", false, "")
	case "clean":
		flags.BoolVar(&force, "force", false, "")
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "모르는 명령: %s\n\n%s", args[0], usage)
		return 2
	}
	id, ok := parseID(flags, args[1:])
	if !ok {
		return 2
	}

	r, err := repo.Open(dir)
	if err == nil && args[0] == "clean" {
		if err = r.Remove(id, force); err == nil {
			fmt.Fprintf(stdout, "%s를 지웠습니다\n", id)
			return 0
		}
	}
	var res run.Result
	if err == nil {
		res, err = runTask(ctx, r, id)
	}
	if err != nil {
		fmt.Fprintln(stderr, "오류:", err)
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			return 1
		}
	} else {
		report(stdout, r, res)
	}
	code, known := exitCodes[res.Status]
	if !known {
		return 1
	}
	return code
}

// parseID는 플래그가 ID 앞에 오든 뒤에 오든 받아들인다.
func parseID(flags *flag.FlagSet, args []string) (string, bool) {
	if flags.Parse(args) != nil {
		return "", false
	}
	id := flags.Arg(0)
	if flags.NArg() > 0 && flags.Parse(flags.Args()[1:]) != nil {
		return "", false
	}
	if id == "" || flags.NArg() > 0 {
		flags.Usage()
		return "", false
	}
	return id, true
}

func runTask(ctx context.Context, r repo.Repo, id string) (run.Result, error) {
	t, err := task.Load(r.Root, id)
	if err != nil {
		return run.Result{}, err
	}
	c, err := config.Load(r.Root)
	if err != nil {
		return run.Result{}, err
	}
	return run.Task(ctx, r, c, t, proc.Local{})
}

func report(w io.Writer, r repo.Repo, res run.Result) {
	rel := func(path string) string {
		if p, err := filepath.Rel(r.Root, path); err == nil {
			return p
		}
		return path
	}
	if res.Status == run.Passed {
		fmt.Fprintf(w, "%s 통과\n", res.Task)
	} else {
		fmt.Fprintf(w, "%s 실패: %s\n", res.Task, res.Reason)
	}
	if res.Commit != "" {
		fmt.Fprintf(w, "  커밋  %.12s (%s)\n", res.Commit, res.Branch)
		fmt.Fprintf(w, "  변경  파일 %d개, +%d -%d\n", res.Files, res.Added, res.Deleted)
	}
	fmt.Fprintf(w, "  위치  %s\n  로그  %s\n", rel(res.Worktree), rel(res.Log))
	if res.Status == run.Passed {
		fmt.Fprintf(w, "\n확인: git diff %.12s %.12s\n합치기: git merge %.12s\n", res.Base, res.Commit, res.Commit)
		return
	}
	if tail := lastLines(res.Log, 15); tail != "" {
		fmt.Fprintf(w, "\n로그 마지막 부분:\n%s\n", tail)
	}
	fmt.Fprintf(w, "\n다시 하려면: orio clean %s --force && orio run %s\n", res.Task, res.Task)
}

func lastLines(path string, n int) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
