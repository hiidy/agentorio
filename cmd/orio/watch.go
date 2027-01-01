package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/hiidy/agentorio/internal/run"
)

const watchInterval = 2 * time.Second

// watch는 ctx가 끝날 때까지 모든 작업을 보여 주고, 터미널이 알림을 띄울 수 있게 상태를 보고한다.
func watch(ctx context.Context, w io.Writer, env run.Env) error {
	reader, last, tty := boardReader{env: env}, "", isTerminal(w)
	var sent reporter
	if tty {
		defer func() { fmt.Fprint(w, sent.update(nil)) }()
	}
	for {
		b, err := reader.read()
		if err != nil {
			return err
		}
		if screen := watchScreen(b, time.Now()); screen != last {
			if last = screen; tty {
				screen = "\x1b[H\x1b[2J" + screen
			}
			if _, err := fmt.Fprint(w, screen); err != nil {
				return err
			}
		}
		if tty {
			fmt.Fprint(w, sent.update(statuses(b)))
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(watchInterval):
		}
	}
}

func watchScreen(b board, now time.Time) string {
	var s strings.Builder
	fmt.Fprintln(&s, b.counts())
	b.list(&s, 0, now)
	if len(b[toDecide])+len(b[stuck])+len(b[toMerge]) > 0 {
		fmt.Fprintln(&s, "\n하나씩 보기: orio review")
	}
	return s.String()
}

// status는 Program Status Protocol(OSC 7501) 기록 하나다. Rex가 탭 표시와 알림으로 바꾼다.
// https://www.superlogical.com/rex/docs/build/program-status
type status struct{ id, state, title, msg string }

// statuses는 알릴 상태를 정한다. 내가 이미 본 작업은 다시 알리지 않는다.
func statuses(b board) []status {
	var need []item
	done := 0
	for _, g := range []group{toDecide, stuck, toMerge} {
		for _, it := range b[g] {
			if it.Seen {
				continue
			}
			if done++; g != toMerge {
				need = append(need, it)
			}
		}
	}
	var out []status
	if len(need) > 0 {
		it := need[0]
		out = append(out, status{"need", "blocked", it.ID + " " + groupNames[it.group], it.res.Reason})
	}
	switch n := len(b[running]); {
	case n > 0:
		out = append(out, status{"batch", "working", "작업", fmt.Sprintf("%d개 진행 중", n)})
	case done > len(need) || len(need) > 1: // 하나뿐이면 위의 알림으로 충분하다
		out = append(out, status{"batch", "done", "모두 끝남", b.counts()})
	}
	return out
}

// reporter는 상태가 바뀔 때만 보고해 같은 일로 여러 번 알리지 않게 한다.
type reporter map[string]status

// update는 터미널에 쓸 내용을 돌려준다. next에 없는 기록은 지운다.
func (r *reporter) update(next []status) string {
	if *r == nil {
		*r = reporter{}
	}
	var out strings.Builder
	keep := map[string]bool{}
	for _, s := range next {
		keep[s.id] = true
		old := (*r)[s.id]
		if s.state == old.state && (s.state != "working" || s == old) {
			continue
		}
		kind := ""
		if s.state == "blocked" {
			kind = ":kind=question"
		}
		fmt.Fprintf(&out, "\x1b]7501;state=%s%s:app=orio:id=%s:title=%s:msg=%s\x1b\\",
			s.state, kind, s.id, encode(s.title, 60), encode(s.msg, 200))
		(*r)[s.id] = s
	}
	for id := range *r {
		if !keep[id] {
			fmt.Fprintf(&out, "\x1b]7501;state=clear:id=%s\x1b\\", id)
			delete(*r, id)
		}
	}
	return out.String()
}

// encode는 제어 문자를 빼고 max 글자로 줄인다. 어기면 터미널이 보고 전체를 버린다.
func encode(s string, max int) string {
	r := []rune(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return ' '
		}
		return c
	}, strings.ToValidUTF8(s, "")))
	return base64.StdEncoding.EncodeToString([]byte(string(r[:min(len(r), max)])))
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
