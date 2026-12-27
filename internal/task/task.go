// Package task는 사람이 쓴 작업 파일(tasks/<ID>.md)을 읽는다.
package task

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Dir은 저장소 루트를 기준으로 작업 파일을 두는 디렉터리다.
const Dir = "tasks"

const idPattern = `[A-Za-z0-9][A-Za-z0-9_-]*`

var (
	validID = regexp.MustCompile(`^` + idPattern + `$`)
	heading = regexp.MustCompile(`^# (` + idPattern + `): (.+)$`)
)

// Task는 에이전트 하나가 맡아 따로 검증할 수 있는 작업이다.
type Task struct {
	ID      string
	Title   string
	Verify  string        // 통과 여부를 정하는 셸 명령
	Timeout time.Duration // 0이면 설정의 기본값을 쓴다
	Human   bool          // 리뷰 결과와 관계없이 사람이 확인한다
	Body    string
}

// Load는 root/tasks/<id>.md를 읽는다.
func Load(root, id string) (Task, error) {
	if !validID.MatchString(id) {
		return Task{}, fmt.Errorf("작업 ID %q를 쓸 수 없습니다. T1처럼 영문, 숫자, -, _만 쓰세요", id)
	}
	rel := filepath.Join(Dir, id+".md")
	data, err := os.ReadFile(filepath.Join(root, rel))
	if errors.Is(err, fs.ErrNotExist) {
		return Task{}, fmt.Errorf("%s 파일이 없습니다. 첫 줄을 '# %s: 제목'으로 시작해 만드세요", rel, id)
	}
	if err != nil {
		return Task{}, err
	}
	t, err := Parse(string(data))
	if err != nil {
		return Task{}, fmt.Errorf("%s: %w", rel, err)
	}
	if t.ID != id {
		return Task{}, fmt.Errorf("%s: 제목의 ID %q가 파일 이름과 다릅니다. 둘을 똑같이 맞추세요", rel, t.ID)
	}
	return t, nil
}

// Parse는 제목, 'key: value' 줄, 빈 줄, 본문 순서로 된 작업 파일을 해석한다.
func Parse(src string) (Task, error) {
	src = strings.TrimSpace(strings.ReplaceAll(src, "\r\n", "\n"))
	first, rest, _ := strings.Cut(src, "\n")
	m := heading.FindStringSubmatch(strings.TrimSpace(first))
	if m == nil {
		return Task{}, errors.New("첫 줄이 '# T1: 제목' 형식이 아닙니다")
	}
	t := Task{ID: m[1], Title: strings.TrimSpace(m[2])}

	// 제목 바로 다음이 빈 줄이면 header는 비어 있다.
	header, body, _ := strings.Cut("\n"+rest, "\n\n")
	for line := range strings.Lines(header) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return Task{}, fmt.Errorf("읽을 수 없는 줄: %q. 'key: value'로 쓰고, 본문은 빈 줄 다음에 쓰세요", line)
		}
		value = strings.TrimSpace(value)
		switch key {
		case "verify":
			t.Verify = value
		case "timeout":
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 {
				return Task{}, fmt.Errorf("timeout %q를 읽을 수 없습니다. '20m'처럼 쓰세요", value)
			}
			t.Timeout = d
		case "review":
			if value != "human" {
				return Task{}, fmt.Errorf("review %q를 쓸 수 없습니다. 사람이 꼭 확인하게 하려면 'review: human'으로 쓰고, 아니면 줄을 지우세요", value)
			}
			t.Human = true
		default:
			return Task{}, fmt.Errorf("%q는 모르는 항목입니다. verify, timeout, review만 쓸 수 있습니다", key)
		}
	}
	if t.Verify == "" {
		return Task{}, errors.New("verify 줄이 없습니다. 제목 바로 아래에 'verify: go test ./...'처럼 추가하세요")
	}
	if t.Body = strings.TrimSpace(body); t.Body == "" {
		return Task{}, errors.New("본문이 비어 있습니다. 완료 조건을 적으세요")
	}
	return t, nil
}
