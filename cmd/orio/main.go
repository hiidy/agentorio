// orio는 작업을 AI 에이전트에게 맡기고, 직접 검증하고, 다른 에이전트의 리뷰를 거친다.
package main

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/hiidy/agentorio/internal/store"
	"github.com/hiidy/agentorio/internal/task"
)

const usage = `사용법:
  orio run <ID> [--json]            tasks/<ID>.md를 맡기고 판정과 리뷰를 거친다
  orio inbox [--json]               내 확인을 기다리는 작업과 나머지 작업을 본다
  orio accept <ID> [--json]         기다리던 작업을 승인한다
  orio reject <ID> "의견" [--json]  의견을 전하고 같은 작업을 다시 맡긴다
  orio clean <ID> [--force]         작업의 worktree, 브랜치, 기록을 지운다

종료 코드:
  0 통과   1 실행 오류   2 잘못된 사용법
  3 에이전트 오류   4 변경 없음   5 verify 실패   6 시간 초과   7 규칙 위반
  8 사람 확인 필요
`

var exitCodes = map[run.Status]int{
	run.Passed: 0, run.AgentFailed: 3, run.NoChange: 4,
	run.VerifyFailed: 5, run.TimedOut: 6, run.Violation: 7, run.NeedsHuman: 8,
}

// operands는 명령마다 필요한 값의 개수다.
var operands = map[string]int{"run": 1, "inbox": 0, "accept": 1, "reject": 2, "clean": 1}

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
	name := args[0]
	if name == "help" || name == "-h" || name == "--help" {
		fmt.Fprint(stdout, usage)
		return 0
	}
	want, ok := operands[name]
	if !ok {
		fmt.Fprintf(stderr, "모르는 명령: %s\n\n%s", name, usage)
		return 2
	}
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	var asJSON, force bool
	if name == "clean" {
		flags.BoolVar(&force, "force", false, "")
	} else {
		flags.BoolVar(&asJSON, "json", false, "")
	}
	vals, err := parse(flags, args[1:])
	if err != nil {
		return 2 // flag가 이미 이유와 사용법을 출력했다
	}
	if len(vals) != want || want == 2 && strings.TrimSpace(vals[1]) == "" {
		flags.Usage()
		return 2
	}

	code, err := command(ctx, dir, name, vals, asJSON, force, stdout, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "오류:", err)
		return 1
	}
	return code
}

// parse는 플래그가 값 앞에 오든 뒤에 오든 받아들인다.
func parse(flags *flag.FlagSet, args []string) (vals []string, err error) {
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return vals, nil
		}
		vals = append(vals, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

func command(ctx context.Context, dir, name string, vals []string, asJSON, force bool, stdout, stderr io.Writer) (int, error) {
	r, err := repo.Open(dir)
	if err != nil {
		return 0, err
	}
	if err := r.InitState(); err != nil {
		return 0, err
	}
	st, err := store.Open(r.DB())
	if err != nil {
		return 0, err
	}
	defer st.Close()

	env := run.Env{Repo: r, Store: st, Runner: proc.Local{}, Progress: func(msg string) {
		fmt.Fprintf(stderr, "[%s] %s\n", vals[0], msg)
	}}
	// 저장된 결과가 깨져 있어도 clean --force로는 지울 수 있어야 한다.
	if name != "clean" || !force {
		if err := env.Recover(); err != nil {
			return 0, err
		}
	}
	switch name {
	case "inbox":
		return 0, inbox(stdout, r, st, asJSON)
	case "clean":
		return 0, clean(stdout, r, st, vals[0], force)
	}

	var res run.Result
	if name == "accept" {
		res, err = env.Accept(vals[0], "")
	} else {
		var t task.Task
		if t, err = task.Load(r.Root, vals[0]); err != nil {
			return 0, err
		}
		if env.Config, err = config.Load(r.Root); err != nil {
			return 0, err
		}
		if name == "run" {
			res, err = env.Start(ctx, t)
		} else {
			res, err = env.Reject(ctx, t, vals[1])
		}
	}
	if err != nil {
		return 0, err
	}
	code, known := exitCodes[res.Status]
	if !known {
		return 0, fmt.Errorf("모르는 판정: %q", res.Status)
	}
	if asJSON {
		return code, writeJSON(stdout, res)
	}
	report(stdout, r, res)
	return code, nil
}

func clean(w io.Writer, r repo.Repo, st *store.Store, id string, force bool) error {
	t, err := st.Get(id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if t.Stage == store.Working && !force {
		return fmt.Errorf("%s는 진행 중입니다. 실행 중인 orio가 없는 것을 확인하고 --force를 붙이세요", id)
	}
	// worktree를 사람이 먼저 지웠어도 남은 기록은 지울 수 있어야 한다.
	if r.Exists(id) || t.ID == "" {
		if err := r.Remove(id, force); err != nil {
			return err
		}
	}
	if err := st.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	fmt.Fprintf(w, "%s를 지웠습니다\n", id)
	return nil
}

func inbox(w io.Writer, r repo.Repo, st *store.Store, asJSON bool) error {
	tasks, err := st.List()
	if err != nil {
		return err
	}
	type item struct {
		Task   string          `json:"task"`
		Stage  store.Stage     `json:"stage"`
		Result json.RawMessage `json:"result,omitempty"`
	}
	items := []item{}
	for _, t := range tasks {
		items = append(items, item{t.ID, t.Stage, t.Result})
	}
	if asJSON {
		return writeJSON(w, items)
	}
	waiting := 0
	for _, t := range tasks {
		if t.Stage == store.Waiting {
			waiting++
		}
	}
	fmt.Fprintf(w, "확인할 작업 %d개\n", waiting)
	label := map[store.Stage]string{store.Working: "진행 중", store.Approved: "승인됨", store.Failed: "실패"}
	for i, t := range tasks {
		var res run.Result
		if len(t.Result) > 0 {
			if err := json.Unmarshal(t.Result, &res); err != nil {
				return fmt.Errorf("%s의 저장된 결과를 읽을 수 없습니다: %w", t.ID, err)
			}
		}
		if t.Stage == store.Waiting {
			fmt.Fprintln(w)
			report(w, r, res)
			continue
		}
		if i == waiting {
			fmt.Fprintln(w, "\n나머지")
		}
		fmt.Fprintf(w, "  %s  %s  %s\n", t.ID, label[t.Stage], res.Title)
	}
	return nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func report(w io.Writer, r repo.Repo, res run.Result) {
	rel := func(path string) string {
		if p, err := filepath.Rel(r.Root, path); err == nil {
			return p
		}
		return path
	}
	switch res.Status {
	case run.Passed:
		fmt.Fprintf(w, "%s 통과: %s\n", res.Task, res.Title)
	case run.NeedsHuman:
		fmt.Fprintf(w, "%s 확인 필요: %s\n  이유  %s\n", res.Task, res.Title, res.Reason)
	default:
		fmt.Fprintf(w, "%s 실패: %s\n", res.Task, res.Reason)
	}
	if res.Commit != "" {
		fmt.Fprintf(w, "  커밋  %.12s (%s)\n", res.Commit, res.Branch)
		fmt.Fprintf(w, "  변경  파일 %d개, +%d -%d, 되돌려 고친 횟수 %d\n", res.Files, res.Added, res.Deleted, res.Rounds)
	}
	if v := res.Review; v != nil {
		fmt.Fprintf(w, "  리뷰  %s (%s, 확신도 %d/10)\n", v.Summary, v.Category, v.Confidence)
		for _, f := range v.Findings {
			fmt.Fprintf(w, "        - %s: %s\n", f.File, f.Problem)
		}
	}
	fmt.Fprintf(w, "  위치  %s\n  로그  %s\n", rel(res.Worktree), rel(res.Log))
	switch res.Status {
	case run.Passed:
		fmt.Fprintf(w, "\n확인: git diff %.12s %.12s\n합치기: git merge %.12s\n", res.Base, res.Commit, res.Commit)
	case run.NeedsHuman:
		fmt.Fprintf(w, "\n확인: git diff %.12s %.12s\n승인: orio accept %s\n반려: orio reject %s \"의견\"\n", res.Base, res.Commit, res.Task, res.Task)
	default:
		if tail := run.Tail(res.Log, 15); tail != "" {
			fmt.Fprintf(w, "\n로그 마지막 부분:\n%s\n", tail)
		}
		fmt.Fprintf(w, "\n이어서 하려면: orio reject %s \"의견\"\n처음부터 하려면: orio clean %s --force && orio run %s\n", res.Task, res.Task, res.Task)
	}
}
