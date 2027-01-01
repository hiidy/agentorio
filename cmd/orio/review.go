package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hiidy/agentorio/internal/proc"
	"github.com/hiidy/agentorio/internal/run"
	"github.com/hiidy/agentorio/internal/store"
)

// reviewer는 내가 볼 작업을 하나씩 보여 주고 결정을 받는다. 휴대폰처럼 좁은 화면에서도 쓴다.
type reviewer struct {
	env    run.Env
	in     *bufio.Reader
	out    io.Writer
	errOut io.Writer
}

// errQuit는 사람이 그만 보겠다고 했거나 입력이 끝났다는 뜻이다.
var errQuit = errors.New("끝내기")

func (v reviewer) run(ctx context.Context) error {
	reader := boardReader{env: v.env}
	b, err := reader.read()
	if err != nil {
		return err
	}
	var ids []string
	for _, g := range []group{toDecide, stuck, toMerge} {
		for _, it := range b[g] {
			ids = append(ids, it.ID)
		}
	}
	for i, id := range ids {
		err := v.task(ctx, &reader, id, fmt.Sprintf("%d/%d", i+1, len(ids)))
		if errors.Is(err, errQuit) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if b, err = reader.read(); err != nil {
		return err
	}
	fmt.Fprintf(v.out, "\n모두 봤습니다. %s\n", b.counts())
	return nil
}

// task는 작업 하나를 보여 주고 다음으로 넘어갈 때까지 명령을 받는다.
func (v reviewer) task(ctx context.Context, reader *boardReader, id, position string) error {
	show := true
	var it item
	for {
		if show {
			// 앞의 작업을 보는 동안 다른 곳에서 바뀌었을 수 있으므로 다시 읽는다.
			t, err := v.env.Store.Get(id)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if it, err = reader.item(t); err != nil {
				return err
			}
			if it.group == running || it.group == merged {
				return nil
			}
			fmt.Fprintf(v.out, "\n── %s ──\n", position)
			describe(v.out, it.res)
			if it.group == stuck {
				printTail(v.out, it.res)
			}
			if it.group == toMerge {
				fmt.Fprintf(v.out, "  합치기  git merge %.12s\n", it.res.Commit)
			}
			if err := v.env.Store.MarkSeen(id); err != nil {
				return err
			}
			show = false
		}

		menu := "[r] 반려  [s] 다음  [q] 끝내기"
		if it.group == toDecide {
			menu = "[a] 승인  " + menu
		}
		if it.res.Commit != "" {
			menu = "[d] diff  " + menu
		}
		key, err := v.ask(ctx, "\n"+menu+"\n> ")
		if err != nil {
			return err
		}
		// 한글 자판으로 눌러도 같은 자리의 글쇠로 받아들인다.
		switch strings.ToLower(key) {
		case "d", "ㅇ":
			if it.res.Commit != "" {
				v.diff(ctx, it.res)
			}
		case "a", "ㅁ":
			if it.group != toDecide {
				fmt.Fprintln(v.out, "승인을 기다리는 작업이 아닙니다.")
				continue
			}
			res, err := v.env.Accept(id, it.res.Commit)
			if err != nil {
				fmt.Fprintln(v.out, "승인하지 못했습니다:", err)
				show = true
				continue
			}
			fmt.Fprintf(v.out, "%s를 승인했습니다. 합치기: git merge %.12s\n", id, res.Commit)
			return nil
		case "r", "ㄱ":
			reason, err := v.ask(ctx, "의견 한 줄 (비우면 취소): ")
			if err != nil {
				return err
			}
			if reason == "" {
				continue
			}
			if err := v.reject(ctx, id, reason); err != nil {
				fmt.Fprintln(v.out, "다시 맡기지 못했습니다:", err)
				show = true
				continue
			}
			fmt.Fprintf(v.out, "%s를 다시 맡겼습니다. 진행 상황: orio watch\n", id)
			return nil
		case "s", "ㄴ":
			return nil
		case "q", "ㅂ":
			return errQuit
		default:
			fmt.Fprintln(v.out, "괄호 안의 글자 하나를 입력하고 Enter를 누르세요.")
		}
	}
}

// ask는 한 줄을 받는다. 입력을 기다리는 중에도 Ctrl-C로 끝낼 수 있다.
func (v reviewer) ask(ctx context.Context, prompt string) (string, error) {
	fmt.Fprint(v.out, prompt)
	type answer struct {
		text string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		text, err := v.in.ReadString('\n')
		got <- answer{text, err}
	}()
	select {
	case <-ctx.Done():
		fmt.Fprintln(v.out)
		return "", errQuit
	case a := <-got:
		// 줄바꿈 없이 끊긴 입력은 다 쓴 것인지 알 수 없으므로 따르지 않는다.
		if errors.Is(a.err, io.EOF) {
			fmt.Fprintln(v.out)
			return "", errQuit
		}
		return strings.TrimSpace(a.text), a.err
	}
}

func (v reviewer) diff(ctx context.Context, res run.Result) {
	cmd := exec.CommandContext(ctx, "git", "diff", res.Base, res.Commit)
	cmd.Dir, cmd.Stdout, cmd.Stderr = v.env.Repo.Root, v.out, v.errOut
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(v.out, "diff를 볼 수 없습니다:", err)
	}
}

// reject는 'orio reject'를 따로 실행하고 작업이 시작되면 돌아온다. 에이전트가 일하는 동안
// 다음 작업을 볼 수 있고, 휴대폰 연결이나 이 터미널이 끊겨도 작업은 계속된다.
func (v reviewer) reject(ctx context.Context, id, reason string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path := filepath.Join(v.env.Repo.LogDir(id), "reject.log")
	log, err := os.Create(path)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(exe, "reject", id, "--", reason)
	cmd.Dir, cmd.Stdout, cmd.Stderr = v.env.Repo.Root, log, log
	proc.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait() // 결과는 종료 코드로 본다
		close(exited)
	}()
	giveUp := time.After(15 * time.Second)
	for {
		select {
		case <-exited:
			// 3 이상은 다시 판정까지 끝났다는 뜻이다.
			if code := cmd.ProcessState.ExitCode(); code == 0 || code >= 3 {
				return nil
			}
			return errors.New(run.Tail(path, 5))
		case <-time.After(50 * time.Millisecond):
			if t, err := v.env.Store.Get(id); err != nil {
				return err
			} else if t.Stage == store.Working {
				return nil
			}
		case <-giveUp:
			return fmt.Errorf("시작됐는지 알 수 없습니다. 'orio inbox'와 %s를 확인하세요", path)
		case <-ctx.Done():
			return errors.New("기다리기를 그만뒀습니다. 'orio inbox'로 상태를 확인하세요")
		}
	}
}
