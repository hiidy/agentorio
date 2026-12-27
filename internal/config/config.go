// Package config는 저장소 루트의 agentorio.json을 읽는다.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// File은 설정 파일 이름이다. 없으면 기본값을 쓴다.
const File = "agentorio.json"

// Config는 어떤 에이전트를 어떤 제한 안에서 실행할지 정한다.
type Config struct {
	// Worker는 구현을 맡길 명령이다. 프롬프트는 표준 입력으로 받는다.
	// {session}은 orio가 작업마다 만든 세션 ID로 바뀐다.
	Worker []string
	// Resume은 지적 사항을 받아 같은 세션을 이어 갈 명령이다.
	// 비어 있으면 Worker를 작업 내용부터 다시 실행한다.
	Resume []string
	// Reviewer는 리뷰를 맡길 명령이다. {prompt}는 리뷰 요청, {schema}는 답변 형식을
	// 적은 JSON Schema 파일 경로로 바뀐다. 비어 있으면 모두 사람이 확인한다.
	Reviewer []string
	// Timeout은 에이전트와 verify 각각에 적용하는 제한 시간이다.
	Timeout time.Duration
	// Protected는 에이전트가 바꾸면 안 되는 경로다. '/'로 끝나면 디렉터리 전체를 뜻한다.
	Protected []string
	// Risky는 바뀌면 사람이 확인할 경로다. 기본 목록에 더해진다.
	Risky []string
}

// defaultRisky는 되돌리기 어렵거나 다른 검사를 무력하게 만들 수 있는 경로다.
var defaultRisky = []string{
	"auth*/", "payment*/", "billing/", "migrations/", "*.sql",
	"go.mod", "go.sum", "package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
	"requirements*.txt", "pyproject.toml", "Cargo.toml", "Cargo.lock",
	".github/", "Dockerfile*", "Makefile", ".gitattributes", ".gitmodules",
	"AGENTS.md", "CLAUDE.md", "GEMINI.md", ".agents/", ".claude/", ".gemini/",
}

// Load는 root/agentorio.json을 기본값 위에 덮어쓴다.
func Load(root string) (Config, error) {
	c := Config{
		Worker: []string{"claude", "-p", "--permission-mode", "acceptEdits", "--session-id", "{session}"},
		Resume: []string{"claude", "-p", "--permission-mode", "acceptEdits", "--resume", "{session}"},
		Reviewer: []string{"agy", "--sandbox", "--output-format", "json",
			"--json-schema", "{schema}", "-p", "{prompt}"},
		Timeout: 30 * time.Minute,
		Risky:   slices.Clone(defaultRisky),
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
		Resume    []string `json:"resume"`
		Reviewer  []string `json:"reviewer"`
		Risky     []string `json:"risky"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return Config{}, fmt.Errorf("%s: %w", File, err)
	}
	if raw.Worker != nil {
		c.Worker, c.Resume = raw.Worker, nil // 기본 Resume은 기본 Worker의 세션만 이어 갈 수 있다
	}
	if raw.Resume != nil {
		c.Resume = raw.Resume
	}
	if raw.Reviewer != nil {
		c.Reviewer = raw.Reviewer
	}
	if len(c.Resume) == 0 && mentions(c.Worker, "{session}") {
		return Config{}, fmt.Errorf("%s: worker가 {session}을 쓰면 resume도 필요합니다. 예: [\"claude\", \"-p\", \"--resume\", \"{session}\"]", File)
	}
	if len(c.Reviewer) > 0 && !mentions(c.Reviewer, "{prompt}") {
		return Config{}, fmt.Errorf("%s: reviewer에 \"{prompt}\" 항목이 없습니다. 리뷰 요청이 들어갈 자리에 추가하세요", File)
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
	for _, rule := range raw.Risky {
		if _, err := path.Match(rule, ""); err != nil || rule == "" {
			return Config{}, fmt.Errorf("%s: risky %q를 읽을 수 없습니다. \"payments/\"나 \"*.sql\"처럼 쓰세요", File, rule)
		}
	}
	c.Risky = append(c.Risky, raw.Risky...)
	return c, nil
}

func mentions(args []string, placeholder string) bool {
	return slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, placeholder) })
}
