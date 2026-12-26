// Package config는 저장소 루트의 agentorio.json을 읽는다.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// File은 설정 파일 이름이다. 없으면 기본값을 쓴다.
const File = "agentorio.json"

// Config는 어떤 에이전트를 어떤 제한 안에서 실행할지 정한다.
type Config struct {
	// Worker는 실행할 명령이다. 프롬프트는 표준 입력으로 받는다.
	Worker []string
	// Timeout은 에이전트와 verify 각각에 적용하는 제한 시간이다.
	Timeout time.Duration
	// Protected는 에이전트가 바꾸면 안 되는 경로다. '/'로 끝나면 디렉터리 전체를 뜻한다.
	Protected []string
}

// Load는 root/agentorio.json을 기본값 위에 덮어쓴다.
func Load(root string) (Config, error) {
	c := Config{
		Worker:  []string{"claude", "-p", "--permission-mode", "acceptEdits"},
		Timeout: 30 * time.Minute,
	}
	data, err := os.ReadFile(filepath.Join(root, File))
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return Config{}, err
	}

	var raw struct {
		Worker    []string `json:"worker"`
		Timeout   string   `json:"timeout"`
		Protected []string `json:"protected"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("%s: %w", File, err)
	}
	if raw.Worker != nil {
		c.Worker = raw.Worker
	}
	if len(c.Worker) == 0 || c.Worker[0] == "" {
		return Config{}, fmt.Errorf("%s: worker가 비어 있습니다. [\"claude\", \"-p\"]처럼 쓰세요", File)
	}
	if raw.Timeout != "" {
		if c.Timeout, err = time.ParseDuration(raw.Timeout); err != nil || c.Timeout <= 0 {
			return Config{}, fmt.Errorf("%s: timeout %q를 읽을 수 없습니다. \"30m\"처럼 쓰세요", File, raw.Timeout)
		}
	}
	c.Protected = raw.Protected
	return c, nil
}
