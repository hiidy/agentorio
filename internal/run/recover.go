package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/hiidy/agentorio/internal/proc"
	"github.com/hiidy/agentorio/internal/store"
)

// acquire는 작업의 잠금을 쥔다. 중단됐는지 확인하는 쪽도 잠깐 잠그므로 조금 기다려 본다.
func (e Env) acquire(id string) (*proc.Lock, error) {
	for i := 0; ; i++ {
		lock, err := proc.TryLock(e.Repo.LockFile(id))
		if !errors.Is(err, proc.ErrLocked) {
			return lock, err
		}
		if i == 20 {
			return nil, fmt.Errorf("%s: %w. 'orio watch'로 끝나기를 기다리세요", id, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Recover는 orio가 갑자기 종료되어 멈춘 작업을 실패로 바꿔 사람이 이어 갈 수 있게 한다.
// orio가 띄운 에이전트가 아직 worktree를 고치고 있으면 끝날 때까지 진행 중으로 둔다.
func (e Env) Recover() error {
	if !proc.CanLock {
		return nil
	}
	tasks, err := e.Store.List()
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.Stage != store.Working {
			continue
		}
		if err := e.recover(t.ID); err != nil {
			return err
		}
	}
	return nil
}

func (e Env) recover(id string) error {
	lock, err := proc.TryLock(e.Repo.LockFile(id))
	if errors.Is(err, proc.ErrLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Release()
	// 잠그기 전에 끝났거나 지워졌을 수 있으므로 다시 읽는다.
	t, err := e.Store.Get(id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// 결과가 없으면 잠금을 쓰기 전의 orio가 만든 작업이라 살아 있는지 알 수 없다.
	if t.Stage != store.Working || len(t.Result) == 0 {
		return nil
	}
	var old Result
	if err := json.Unmarshal(t.Result, &old); err != nil {
		return fmt.Errorf("%s의 저장된 결과를 읽을 수 없습니다. 'orio clean %s --force'로 지우세요: %w", id, id, err)
	}
	return e.finish(Result{
		Task: id, Title: old.Title, Branch: old.Branch, Worktree: old.Worktree, Base: old.Base, Commit: old.Commit,
		Status: AgentFailed, Reason: "중단됨: orio가 갑자기 종료되었습니다", Rounds: t.Rounds,
		Log: filepath.Join(e.Repo.LogDir(id), strconv.Itoa(t.Attempts), "agent.log"),
	})
}
