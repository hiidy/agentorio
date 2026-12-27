// Package gate는 verify를 통과한 변경을 자동으로 통과시킬지, 고치게 할지, 사람에게 보일지 정한다.
// 안전하다고 확인된 것만 통과시키고 나머지는 사람에게 보낸다.
package gate

import (
	"fmt"
	"path"
	"strings"

	"github.com/hiidy/agentorio/internal/repo"
	"github.com/hiidy/agentorio/internal/review"
)

// Action은 다음에 할 일이다.
type Action int

const (
	Human Action = iota // 기본값이 사람 확인이어야 빠뜨린 경우도 안전하다
	Fix
	Pass
)

// MinConfidence는 자동 통과에 필요한 리뷰어의 확신도다.
const MinConfidence = 8

// Input은 판단에 쓰는 모든 정보다.
type Input struct {
	HumanOnly bool // 작업 파일에 review: human이 있음
	Changes   []repo.Change
	Risky     []string
	Verdict   *review.Verdict // 리뷰하지 못했으면 nil
	NoVerdict string          // 리뷰하지 못한 이유
	CanFix    bool            // 되돌려 보낼 횟수가 남음
}

// Decide는 위에서부터 처음 맞는 규칙을 따른다.
func Decide(in Input) (Action, string) {
	if in.HumanOnly {
		return Human, "작업 파일에 review: human이 있습니다"
	}
	for _, c := range in.Changes {
		if rule := match(in.Risky, c.Path); rule != "" {
			return Human, fmt.Sprintf("중요한 경로를 바꿨습니다: %s (%s)", c.Path, rule)
		}
	}
	for _, c := range in.Changes {
		if c.Binary {
			return Human, "내용을 비교할 수 없는 파일을 바꿨습니다: " + c.Path
		}
		if c.Deleted > 0 && isTest(c.Path) {
			return Human, "기존 테스트를 고치거나 지웠습니다: " + c.Path
		}
	}
	v := in.Verdict
	if v == nil {
		return Human, "리뷰 결과가 없습니다: " + in.NoVerdict
	}
	if v.Checks.TestsWeakened {
		return Human, "리뷰어가 테스트가 약해졌다고 봤습니다"
	}
	if n := len(v.Findings); n > 0 {
		if in.CanFix {
			return Fix, fmt.Sprintf("리뷰어가 문제 %d개를 찾았습니다", n)
		}
		return Human, fmt.Sprintf("고친 뒤에도 리뷰어의 지적이 %d개 남았습니다", n)
	}
	for _, c := range []struct {
		yes bool
		why string
	}{
		{v.Checks.HardToReverse, "되돌리기 어려운 동작이 있습니다"},
		{v.Checks.InterfaceChange, "공개 API, 설정, 저장 형식이 바뀝니다"},
		{v.Checks.UntestedBehavior, "테스트가 확인하지 않는 동작이 있습니다"},
		{v.Checks.ArbitraryDecision, "작업에 없는 내용을 에이전트가 정했습니다"},
	} {
		if c.yes {
			return Human, "리뷰어 판단: " + c.why
		}
	}
	if !safe(v.Category, in.Changes) {
		return Human, fmt.Sprintf("자동으로 통과시키는 종류가 아닙니다: %s", v.Category)
	}
	if v.Confidence < MinConfidence {
		return Human, fmt.Sprintf("리뷰어의 확신도가 낮습니다: %d/10", v.Confidence)
	}
	return Pass, ""
}

// safe는 자동 통과를 허용할 종류인지 본다. 파일로 확인할 수 있는 주장은 직접 확인한다.
func safe(category string, changes []repo.Change) bool {
	all := func(ok func(string) bool) bool {
		for _, c := range changes {
			if !ok(c.Path) {
				return false
			}
		}
		return true
	}
	switch category {
	case "docs":
		return all(func(p string) bool { return path.Ext(p) == ".md" || path.Ext(p) == ".txt" })
	case "tests":
		return all(isTest)
	case "bugfix":
		return true
	}
	return false
}

func isTest(p string) bool {
	return match([]string{"test/", "tests/", "__tests__/", "testdata/", "spec/",
		"*_test.*", "test_*", "*.test.*", "*.spec.*", "*Test.java", "*Tests.cs"}, p) != ""
}

// match는 p에 맞는 첫 규칙을 돌려준다. '/'로 끝나는 규칙은 어느 깊이의 디렉터리든,
// 중간에 '/'가 있으면 루트부터의 경로를, 나머지는 파일 이름을 본다.
func match(rules []string, p string) string {
	p = strings.ToLower(p)
	for _, rule := range rules {
		pat := strings.ToLower(rule)
		dir, isDir := strings.CutSuffix(pat, "/")
		switch {
		case isDir && strings.Contains(dir, "/"):
			if strings.HasPrefix(p, pat) {
				return rule
			}
		case isDir:
			for seg := range strings.SplitSeq(path.Dir(p), "/") {
				if ok, _ := path.Match(dir, seg); ok {
					return rule
				}
			}
		case strings.Contains(pat, "/"):
			if ok, _ := path.Match(pat, p); ok {
				return rule
			}
		default:
			if ok, _ := path.Match(pat, path.Base(p)); ok {
				return rule
			}
		}
	}
	return ""
}
