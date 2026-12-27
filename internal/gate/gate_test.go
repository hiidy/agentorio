package gate

import (
	"strings"
	"testing"

	"github.com/hiidy/agentorio/internal/repo"
	"github.com/hiidy/agentorio/internal/review"
)

func TestDecide(t *testing.T) {
	bug := []review.Finding{{File: "a.go", Problem: "p"}}
	tests := map[string]struct {
		edit func(*Input)
		want Action
		why  string
	}{
		"안전한 버그 수정":  {func(in *Input) {}, Pass, ""},
		"사람 지정":      {func(in *Input) { in.HumanOnly = true }, Human, "review: human"},
		"중요 경로":      {func(in *Input) { in.Changes[0].Path = "src/Auth/login.go" }, Human, "auth*/"},
		"중요 경로의 지적":  {func(in *Input) { in.Changes[0].Path = "go.mod"; in.Verdict.Findings = bug }, Human, "go.mod"},
		"바이너리":       {func(in *Input) { in.Changes[0].Binary = true }, Human, "비교할 수 없는"},
		"기존 테스트 수정":  {func(in *Input) { in.Changes[1].Deleted = 1 }, Human, "기존 테스트"},
		"리뷰 없음":      {func(in *Input) { in.Verdict, in.NoVerdict = nil, "시간 초과" }, Human, "시간 초과"},
		"테스트 약화":     {func(in *Input) { in.Verdict.Checks.TestsWeakened = true; in.Verdict.Findings = bug }, Human, "약해졌다"},
		"지적":         {func(in *Input) { in.Verdict.Findings = bug }, Fix, "1개"},
		"횟수를 넘긴 지적":  {func(in *Input) { in.Verdict.Findings = bug; in.CanFix = false }, Human, "남았습니다"},
		"되돌리기 어려움":   {func(in *Input) { in.Verdict.Checks.HardToReverse = true }, Human, "되돌리기"},
		"인터페이스 변경":   {func(in *Input) { in.Verdict.Checks.InterfaceChange = true }, Human, "공개 API"},
		"테스트 없는 동작":  {func(in *Input) { in.Verdict.Checks.UntestedBehavior = true }, Human, "확인하지 않는"},
		"임의 결정":      {func(in *Input) { in.Verdict.Checks.ArbitraryDecision = true }, Human, "에이전트가 정했"},
		"새 기능":       {func(in *Input) { in.Verdict.Category = "feature" }, Human, "feature"},
		"문서라는 거짓 주장": {func(in *Input) { in.Verdict.Category = "docs" }, Human, "docs"},
		"낮은 확신도":     {func(in *Input) { in.Verdict.Confidence = 7 }, Human, "7/10"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			in := Input{
				Changes: []repo.Change{{Path: "a.go", Added: 1, Deleted: 1}, {Path: "a_test.go", Added: 5}},
				Risky:   []string{"auth*/", "go.mod"},
				Verdict: &review.Verdict{Category: "bugfix", Confidence: 8},
				CanFix:  true,
			}
			tt.edit(&in)
			got, why := Decide(in)
			if got != tt.want || !strings.Contains(why, tt.why) || (why == "") != (got == Pass) {
				t.Errorf("Decide = %v %q, want %v %q", got, why, tt.want, tt.why)
			}
		})
	}
}

func TestMatch(t *testing.T) {
	for _, tt := range []struct {
		rule, path string
		want       bool
	}{
		{"migrations/", "db/migrations/001.go", true},
		{"migrations/", "docs/migrations.md", false},
		{"auth*/", "internal/authn/x.go", true},
		{"src/core/", "src/core/x.go", true},
		{"src/core/", "lib/src/core/x.go", false},
		{"*.sql", "a/b.SQL", true},
		{"cfg/*.yml", "cfg/a.yml", true},
		{"cfg/*.yml", "x/cfg/a.yml", false},
		{"go.mod", "tools/go.mod", true},
	} {
		if got := match([]string{tt.rule}, tt.path) != ""; got != tt.want {
			t.Errorf("match(%q, %q) = %v", tt.rule, tt.path, got)
		}
	}
}
