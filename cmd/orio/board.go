package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/hiidy/agentorio/internal/repo"
	"github.com/hiidy/agentorio/internal/run"
	"github.com/hiidy/agentorio/internal/store"
)

// group은 작업에 대해 내가 할 일이다. 급한 것부터 적는다.
type group int

const (
	toDecide group = iota // 승인하거나 반려한다
	stuck                 // 의견을 주거나 버린다
	toMerge               // 마지막으로 보고 합친다
	running               // 할 일이 없다
	merged                // 지워도 된다
	groups
)

var groupNames = [groups]string{"확인", "막힘", "검수", "진행 중", "합침"}

var phaseNames = map[store.Phase]string{
	"": "준비 중", store.Implementing: "구현 중", store.Verifying: "검증 중", store.Reviewing: "리뷰 중",
}

type item struct {
	store.Task
	group group
	res   run.Result
}

// board는 모든 작업을 내가 할 일에 따라 나눈다.
type board [groups][]item

// boardReader는 합쳤는지 확인한 결과를 기억해 두고 현재 브랜치가 움직일 때만 다시 확인한다.
type boardReader struct {
	env    run.Env
	head   string
	merged map[string]bool
}

// read는 중단된 작업을 먼저 정리하고 읽는다.
func (b *boardReader) read() (board, error) {
	var out board
	if err := b.env.Recover(); err != nil {
		return out, err
	}
	tasks, err := b.env.Store.List()
	if err != nil {
		return out, err
	}
	for _, t := range tasks {
		it, err := b.item(t)
		if err != nil {
			return out, err
		}
		out[it.group] = append(out[it.group], it)
	}
	return out, nil
}

func (b *boardReader) item(t store.Task) (item, error) {
	it := item{Task: t}
	if len(t.Result) > 0 {
		if err := json.Unmarshal(t.Result, &it.res); err != nil {
			return it, fmt.Errorf("%s의 저장된 결과를 읽을 수 없습니다. 'orio clean %s --force'로 지우세요: %w", t.ID, t.ID, err)
		}
	}
	switch t.Stage {
	case store.Waiting:
		it.group = toDecide
	case store.Failed:
		it.group = stuck
	case store.Working:
		it.group = running
	case store.Approved:
		it.group = toMerge
		if ok, err := b.isMerged(it.res.Commit); err != nil {
			return it, err
		} else if ok {
			it.group = merged
		}
	default:
		return it, fmt.Errorf("%s: 모르는 단계 %q입니다. orio를 업데이트하세요", t.ID, t.Stage)
	}
	return it, nil
}

func (b *boardReader) isMerged(commit string) (bool, error) {
	root := b.env.Repo.Root
	head, err := repo.Head(root)
	if err != nil {
		return false, err
	}
	if head != b.head {
		b.head, b.merged = head, map[string]bool{}
	}
	ok, known := b.merged[commit]
	if !known {
		ok = repo.Descends(root, commit, head)
		b.merged[commit] = ok
	}
	return ok, nil
}

// counts는 "확인 2 · 막힘 1"처럼 비어 있지 않은 묶음의 개수다.
func (b board) counts() string {
	var parts []string
	for g, items := range b {
		if len(items) > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", groupNames[g], len(items)))
		}
	}
	if len(parts) == 0 {
		return "작업이 없습니다"
	}
	return strings.Join(parts, " · ")
}

// list는 from부터 나머지 묶음을 작업마다 두 줄로 보여 준다.
func (b board) list(w io.Writer, from group, now time.Time) {
	for g := from; g < groups; g++ {
		if len(b[g]) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s\n", groupNames[g])
		for _, it := range b[g] {
			fmt.Fprintf(w, "  %s  %s\n", it.ID, it.res.Title)
			switch g {
			case running:
				fmt.Fprintf(w, "      %s · %s", phaseNames[it.Phase], elapsed(now.Sub(it.Started)))
				if it.Rounds > 0 {
					fmt.Fprintf(w, " · 재시도 %d/%d", it.Rounds, run.MaxRounds)
				}
				fmt.Fprintln(w)
			case merged:
				fmt.Fprintf(w, "      정리: orio clean %s\n", it.ID)
			default:
				if it.res.Reason != "" {
					fmt.Fprintf(w, "      %s\n", it.res.Reason)
				}
			}
		}
	}
}

func elapsed(d time.Duration) string {
	switch m := int(d.Minutes()); {
	case m < 1:
		return "방금 시작"
	case m < 60:
		return fmt.Sprintf("%d분", m)
	default:
		return fmt.Sprintf("%d시간 %d분", m/60, m%60)
	}
}
